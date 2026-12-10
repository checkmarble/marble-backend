package infra

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/dto"
	"github.com/checkmarble/marble-backend/models"
)

const testOfflineLicenseKid = "test-kid"

func generateOfflineLicenseKey(t *testing.T, curve elliptic.Curve) *ecdsa.PrivateKey {
	t.Helper()

	key, err := ecdsa.GenerateKey(curve, rand.Reader)
	require.NoError(t, err)

	return key
}

func validOfflineLicenseClaims() OfflineLicenseClaims {
	now := time.Now()

	return OfflineLicenseClaims{
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    OFFLINE_LICENSE_ISSUER,
			ID:        "license-id",
			IssuedAt:  jwt.NewNumericDate(now),
			NotBefore: jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(24 * time.Hour)),
		},
		Key:          "0123456789abcdef0123456789abcdef",
		Entitlements: dto.LicenseEntitlements{Sso: true, Workflows: true},
	}
}

func signOfflineLicense(t *testing.T, method jwt.SigningMethod, key any, kid string, claims OfflineLicenseClaims) string {
	t.Helper()

	token := jwt.NewWithClaims(method, claims)
	if kid != "" {
		token.Header["kid"] = kid
	}

	signed, err := token.SignedString(key)
	require.NoError(t, err)

	return signed
}

func TestVerifyOfflineLicense(t *testing.T) {
	key := generateOfflineLicenseKey(t, elliptic.P384())
	keys := map[string]*ecdsa.PublicKey{testOfflineLicenseKid: &key.PublicKey}

	sign := func(mutate func(*OfflineLicenseClaims)) string {
		claims := validOfflineLicenseClaims()
		if mutate != nil {
			mutate(&claims)
		}

		return signOfflineLicense(t, jwt.SigningMethodES384, key, testOfflineLicenseKid, claims)
	}

	t.Run("valid", func(t *testing.T) {
		license, err := verifyOfflineLicense(t.Context(), sign(nil), keys, nil)

		require.NoError(t, err)
		require.Equal(t, models.VALID, license.LicenseValidationCode)
		require.Equal(t, models.LicenseEntitlements{Sso: true, Workflows: true}, license.LicenseEntitlements)
	})

	t.Run("expired", func(t *testing.T) {
		token := sign(func(c *OfflineLicenseClaims) {
			c.ExpiresAt = jwt.NewNumericDate(time.Now().Add(-time.Hour))
		})

		license, err := verifyOfflineLicense(t.Context(), token, keys, nil)

		require.NoError(t, err)
		require.Equal(t, models.EXPIRED, license.LicenseValidationCode)
		require.Equal(t, models.LicenseEntitlements{}, license.LicenseEntitlements)
	})

	t.Run("revoked", func(t *testing.T) {
		license, err := verifyOfflineLicense(t.Context(), sign(nil), keys, map[string]struct{}{"license-id": {}})

		require.NoError(t, err)
		require.Equal(t, models.SUSPENDED, license.LicenseValidationCode)
		require.Equal(t, models.LicenseEntitlements{}, license.LicenseEntitlements)
	})

	invalid := map[string]func() string{
		"not yet valid": func() string {
			return sign(func(c *OfflineLicenseClaims) { c.NotBefore = jwt.NewNumericDate(time.Now().Add(time.Hour)) })
		},
		"issued in the future": func() string {
			return sign(func(c *OfflineLicenseClaims) { c.IssuedAt = jwt.NewNumericDate(time.Now().Add(time.Hour)) })
		},
		"missing expiration": func() string {
			return sign(func(c *OfflineLicenseClaims) { c.ExpiresAt = nil })
		},
		"wrong issuer": func() string {
			return sign(func(c *OfflineLicenseClaims) { c.Issuer = "https://example.com" })
		},
		"missing id": func() string {
			return sign(func(c *OfflineLicenseClaims) { c.ID = "" })
		},
		"expired with an untrusted key": func() string {
			claims := validOfflineLicenseClaims()
			claims.ExpiresAt = jwt.NewNumericDate(time.Now().Add(-time.Hour))

			return signOfflineLicense(t, jwt.SigningMethodES384,
				generateOfflineLicenseKey(t, elliptic.P384()), testOfflineLicenseKid, claims)
		},
		"unknown kid": func() string {
			return signOfflineLicense(t, jwt.SigningMethodES384, key, "other-kid", validOfflineLicenseClaims())
		},
		"missing kid": func() string {
			return signOfflineLicense(t, jwt.SigningMethodES384, key, "", validOfflineLicenseClaims())
		},
		"untrusted key": func() string {
			return signOfflineLicense(t, jwt.SigningMethodES384,
				generateOfflineLicenseKey(t, elliptic.P384()), testOfflineLicenseKid, validOfflineLicenseClaims())
		},
		"ES256": func() string {
			return signOfflineLicense(t, jwt.SigningMethodES256,
				generateOfflineLicenseKey(t, elliptic.P256()), testOfflineLicenseKid, validOfflineLicenseClaims())
		},
		"HS384": func() string {
			return signOfflineLicense(t, jwt.SigningMethodHS384, []byte("secret"), testOfflineLicenseKid, validOfflineLicenseClaims())
		},
		"none": func() string {
			return signOfflineLicense(t, jwt.SigningMethodNone, jwt.UnsafeAllowNoneSignatureType,
				testOfflineLicenseKid, validOfflineLicenseClaims())
		},
		"tampered payload": func() string {
			parts := strings.Split(sign(nil), ".")

			tampered := validOfflineLicenseClaims()
			tampered.Entitlements = dto.LicenseEntitlements{Sso: true, Workflows: true, Analytics: true}

			forged := signOfflineLicense(t, jwt.SigningMethodES384,
				generateOfflineLicenseKey(t, elliptic.P384()), testOfflineLicenseKid, tampered)
			parts[1] = strings.Split(forged, ".")[1]

			return strings.Join(parts, ".")
		},
		"malformed": func() string {
			return "eyJnot.a.token"
		},
	}

	for name, token := range invalid {
		t.Run(name, func(t *testing.T) {
			license, err := verifyOfflineLicense(t.Context(), token(), keys, nil)

			require.Error(t, err)
			require.Equal(t, models.NOT_FOUND, license.LicenseValidationCode)
			require.Equal(t, models.LicenseEntitlements{}, license.LicenseEntitlements)
		})
	}
}

func TestParseOfflineLicensePublicKeys(t *testing.T) {
	encode := func(key any) string {
		der, err := x509.MarshalPKIXPublicKey(key)
		require.NoError(t, err)

		return base64.StdEncoding.EncodeToString(der)
	}

	t.Run("hardcoded keys", func(t *testing.T) {
		keys, err := parseOfflineLicensePublicKeys(offlineLicensePublicKeys)

		require.NoError(t, err)
		require.Len(t, keys, len(offlineLicensePublicKeys))
	})

	t.Run("P-384", func(t *testing.T) {
		key := generateOfflineLicenseKey(t, elliptic.P384())

		keys, err := parseOfflineLicensePublicKeys(map[string]string{"kid": encode(&key.PublicKey)})

		require.NoError(t, err)
		require.True(t, key.PublicKey.Equal(keys["kid"]))
	})

	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	invalid := map[string]string{
		"not base64": "not base64!",
		"not DER":    base64.StdEncoding.EncodeToString([]byte("garbage")),
		"P-256":      encode(&generateOfflineLicenseKey(t, elliptic.P256()).PublicKey),
		"RSA":        encode(&rsaKey.PublicKey),
	}

	for name, encoded := range invalid {
		t.Run(name, func(t *testing.T) {
			_, err := parseOfflineLicensePublicKeys(map[string]string{"kid": encoded})

			require.ErrorContains(t, err, `"kid"`)
		})
	}
}

func TestParseOfflineLicensePrivateKey(t *testing.T) {
	encode := func(key any) string {
		der, err := x509.MarshalPKCS8PrivateKey(key)
		require.NoError(t, err)

		return base64.StdEncoding.EncodeToString(der)
	}

	t.Run("P-384", func(t *testing.T) {
		key := generateOfflineLicenseKey(t, elliptic.P384())

		parsed, err := ParseOfflineLicensePrivateKey(encode(key) + "\n")

		require.NoError(t, err)
		require.True(t, key.Equal(parsed))
	})

	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	invalid := map[string]string{
		"not base64": "not base64!",
		"not DER":    base64.StdEncoding.EncodeToString([]byte("garbage")),
		"P-256":      encode(generateOfflineLicenseKey(t, elliptic.P256())),
		"RSA":        encode(rsaKey),
	}

	for name, encoded := range invalid {
		t.Run(name, func(t *testing.T) {
			_, err := ParseOfflineLicensePrivateKey(encoded)

			require.Error(t, err)
		})
	}
}

func TestNewLicenseConfiguration(t *testing.T) {
	t.Run("online license", func(t *testing.T) {
		config := NewLicenseConfiguration("0123456789abcdef0123456789abcdef", true)

		require.Equal(t, models.LicenseConfiguration{
			LicenseKey:             "0123456789abcdef0123456789abcdef",
			KillIfReadLicenseError: true,
		}, config)
	})

	t.Run("offline license", func(t *testing.T) {
		token := signOfflineLicense(t, jwt.SigningMethodES384,
			generateOfflineLicenseKey(t, elliptic.P384()), testOfflineLicenseKid, validOfflineLicenseClaims())

		config := NewLicenseConfiguration(token, false)

		require.Equal(t, models.LicenseConfiguration{
			LicenseKey:     "0123456789abcdef0123456789abcdef",
			OfflineLicense: token,
		}, config)
	})

	t.Run("malformed offline license", func(t *testing.T) {
		config := NewLicenseConfiguration("eyJnot.a.token", false)

		require.Equal(t, models.LicenseConfiguration{OfflineLicense: "eyJnot.a.token"}, config)
	})
}
