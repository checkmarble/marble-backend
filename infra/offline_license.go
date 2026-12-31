package infra

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/golang-jwt/jwt/v5"

	"github.com/checkmarble/marble-backend/dto"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/utils"
)

const (
	OFFLINE_LICENSE_ISSUER = "https://api.checkmarble.com"
	OFFLINE_LICENSE_LEEWAY = time.Minute
)

// Public keys trusted to sign offline licenses, indexed by `kid`, as base64-encoded DER (SPKI)
// P-384 keys. A new key must ship in a release before any license is signed with it.
var offlineLicensePublicKeys = map[string]string{
	"8e49d7c6-8c00-43be-b0b2-92e5bab95f17": "MHYwEAYHKoZIzj0CAQYFK4EEACIDYgAEGit83nyouGJXe1ffXhzySf3ORvmwJf9Vq5K5o9zZaKmLS9Tw+DyE0xMeIdHmTyk3HkSIzBIrSy2/LYNeDUJ1QKVEtnouf/uvVzFhpK8E3zNSIOvRmSLGO14P1Z/s5Y0j", // 2026-12-22
}

// Offline licenses cannot be checked against the license server, so revoking one requires
// listing its `jti` here.
var revokedOfflineLicenses = map[string]struct{}{}

var OfflineLicenseSigningMethod = jwt.SigningMethodES384

type OfflineLicenseClaims struct {
	jwt.RegisteredClaims

	Key          string                  `json:"key"`
	Entitlements dto.LicenseEntitlements `json:"entitlements"`
}

var offlineLicenseKeys = sync.OnceValue(func() map[string]*ecdsa.PublicKey {
	keys, err := parseOfflineLicensePublicKeys(offlineLicensePublicKeys)
	if err != nil {
		panic(err)
	}

	return keys
})

func NewLicenseConfiguration(rawKey string, killIfReadLicenseError bool) models.LicenseConfiguration {
	config := models.LicenseConfiguration{
		LicenseKey:             rawKey,
		KillIfReadLicenseError: killIfReadLicenseError,
	}

	if !isOfflineLicense(rawKey) {
		return config
	}

	config.OfflineLicense = rawKey
	config.LicenseKey = ""

	// The embedded license key is used in metrics telemetry in order to identify the deployment.
	var claims OfflineLicenseClaims
	if _, _, err := jwt.NewParser().ParseUnverified(rawKey, &claims); err == nil {
		config.LicenseKey = claims.Key
	}

	return config
}

func isOfflineLicense(key string) bool {
	return strings.HasPrefix(key, "eyJ") && strings.Count(key, ".") == 2
}

func parseOfflineLicensePublicKey(encoded string) (*ecdsa.PublicKey, error) {
	der, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, errors.Wrap(err, "could not decode offline license public key")
	}

	key, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return nil, errors.Wrap(err, "could not parse offline license public key")
	}

	ecKey, ok := key.(*ecdsa.PublicKey)
	if !ok || ecKey.Curve != elliptic.P384() {
		return nil, errors.New("offline license public key is not a P-384 ECDSA key")
	}

	return ecKey, nil
}

func ParseOfflineLicensePrivateKey(encoded string) (*ecdsa.PrivateKey, error) {
	der, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encoded))
	if err != nil {
		return nil, errors.Wrap(err, "could not decode offline license private key")
	}

	key, err := x509.ParsePKCS8PrivateKey(der)
	if err != nil {
		return nil, errors.Wrap(err, "could not parse offline license private key")
	}

	ecKey, ok := key.(*ecdsa.PrivateKey)
	if !ok || ecKey.Curve != elliptic.P384() {
		return nil, errors.New("offline license private key is not a P-384 ECDSA key")
	}

	return ecKey, nil
}

func parseOfflineLicensePublicKeys(encodedKeys map[string]string) (map[string]*ecdsa.PublicKey, error) {
	keys := make(map[string]*ecdsa.PublicKey, len(encodedKeys))

	for kid, encoded := range encodedKeys {
		key, err := parseOfflineLicensePublicKey(encoded)
		if err != nil {
			return nil, errors.Wrapf(err, "invalid offline license public key %q", kid)
		}

		keys[kid] = key
	}

	return keys, nil
}

func verifyOfflineLicense(ctx context.Context, token string, keys map[string]*ecdsa.PublicKey, revoked map[string]struct{}) (models.LicenseValidation, error) {
	parser := jwt.NewParser(
		jwt.WithValidMethods([]string{OfflineLicenseSigningMethod.Alg()}),
		jwt.WithIssuer(OFFLINE_LICENSE_ISSUER),
		jwt.WithExpirationRequired(),
		jwt.WithIssuedAt(),
		jwt.WithLeeway(OFFLINE_LICENSE_LEEWAY),
	)

	var (
		kid    string
		claims OfflineLicenseClaims
	)

	_, err := parser.ParseWithClaims(token, &claims, func(t *jwt.Token) (any, error) {
		kid, _ = t.Header["kid"].(string)

		key, ok := keys[kid]
		if !ok {
			return nil, errors.Newf("unknown offline license signing key %q", kid)
		}

		return key, nil
	})

	switch {
	case errors.Is(err, jwt.ErrTokenExpired):
		return models.LicenseValidation{LicenseValidationCode: models.EXPIRED}, nil
	case err != nil:
		return models.NewNotFoundLicense(), errors.Wrap(err, "invalid offline license")
	case claims.ID == "":
		return models.NewNotFoundLicense(), errors.New("offline license has no identifier")
	}

	if _, ok := revoked[claims.ID]; ok {
		return models.LicenseValidation{LicenseValidationCode: models.SUSPENDED}, nil
	}

	utils.LoggerFromContext(ctx).InfoContext(ctx, "offline license verified",
		"license_id", claims.ID,
		"kid", kid,
		"entitlements", enabledEntitlements(claims.Entitlements),
		"expires_at", claims.ExpiresAt.Time,
	)

	return models.LicenseValidation{
		LicenseValidationCode: models.VALID,
		LicenseEntitlements:   models.LicenseEntitlements(claims.Entitlements),
	}, nil
}

func enabledEntitlements(entitlements dto.LicenseEntitlements) []string {
	raw, err := json.Marshal(entitlements)
	if err != nil {
		return nil
	}

	var fields map[string]bool
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil
	}

	enabled := make([]string, 0, len(fields))
	for name, on := range fields {
		if on {
			enabled = append(enabled, name)
		}
	}

	slices.Sort(enabled)

	return enabled
}
