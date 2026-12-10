package infra

import (
	"context"
	"crypto/ecdsa"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/golang-jwt/jwt/v5"

	"github.com/checkmarble/marble-backend/dto"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/utils"
)

const offlineLicenseSigningNotConfigured = "OFFLINE_LICENSE_KEY_ID and OFFLINE_LICENSE_PRIVATE_KEY are not set"

// The zero value is a disabled signer, so that components which never configure one still
// report a meaningful reason.
type OfflineLicenseSigner struct {
	kid               string
	key               *ecdsa.PrivateKey
	unavailableReason string
}

func NewOfflineLicenseSigner(ctx context.Context, kid, encodedKey string) OfflineLicenseSigner {
	logger := utils.LoggerFromContext(ctx)
	signer := newOfflineLicenseSigner(kid, encodedKey, offlineLicenseKeys())

	switch {
	case signer.key != nil:
		logger.InfoContext(ctx, "offline license signing enabled", "kid", kid)
	case kid != "" || encodedKey != "":
		logger.WarnContext(ctx, "offline license signing disabled", "reason", signer.unavailableReason)
	}

	return signer
}

func newOfflineLicenseSigner(kid, encodedKey string, publicKeys map[string]*ecdsa.PublicKey) OfflineLicenseSigner {
	disabled := func(reason string) OfflineLicenseSigner {
		return OfflineLicenseSigner{unavailableReason: reason}
	}

	switch {
	case kid == "" && encodedKey == "":
		return disabled(offlineLicenseSigningNotConfigured)
	case kid == "":
		return disabled("OFFLINE_LICENSE_KEY_ID is not set")
	case encodedKey == "":
		return disabled("OFFLINE_LICENSE_PRIVATE_KEY is not set")
	}

	key, err := ParseOfflineLicensePrivateKey(encodedKey)
	if err != nil {
		return disabled(err.Error())
	}

	publicKey, ok := publicKeys[kid]
	if !ok {
		return disabled("offline license key " + kid + " is not a known public key")
	}
	if !publicKey.Equal(&key.PublicKey) {
		return disabled("offline license private key does not match the public key for " + kid)
	}

	return OfflineLicenseSigner{kid: kid, key: key}
}

func (s OfflineLicenseSigner) Available() error {
	if s.key != nil {
		return nil
	}

	reason := s.unavailableReason
	if reason == "" {
		reason = offlineLicenseSigningNotConfigured
	}

	return errors.Wrap(models.OfflineLicenseSigningUnavailableError, reason)
}

func (s OfflineLicenseSigner) Kid() string {
	return s.kid
}

func (s OfflineLicenseSigner) Sign(claims OfflineLicenseClaims) (string, error) {
	if err := s.Available(); err != nil {
		return "", err
	}

	return SignOfflineLicense(s.key, s.kid, claims)
}

// Like regular licenses, the license stops being valid at the start of expiresOn, in UTC.
func NewOfflineLicenseClaims(id, key string, signedAt, expiresOn time.Time, entitlements dto.LicenseEntitlements) OfflineLicenseClaims {
	return OfflineLicenseClaims{
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    OFFLINE_LICENSE_ISSUER,
			ID:        id,
			IssuedAt:  jwt.NewNumericDate(signedAt),
			NotBefore: jwt.NewNumericDate(signedAt),
			ExpiresAt: jwt.NewNumericDate(expiresOn.UTC().Truncate(24 * time.Hour)),
		},
		Key:          key,
		Entitlements: entitlements,
	}
}

func SignOfflineLicense(key *ecdsa.PrivateKey, kid string, claims OfflineLicenseClaims) (string, error) {
	token := jwt.NewWithClaims(OfflineLicenseSigningMethod, claims)
	token.Header["kid"] = kid

	signed, err := token.SignedString(key)
	if err != nil {
		return "", errors.Wrap(err, "could not sign offline license")
	}

	return signed, nil
}
