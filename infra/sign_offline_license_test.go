package infra

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/x509"
	"encoding/base64"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/dto"
	"github.com/checkmarble/marble-backend/models"
)

func encodeOfflineLicensePrivateKey(t *testing.T, key *ecdsa.PrivateKey) string {
	t.Helper()

	der, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)

	return base64.StdEncoding.EncodeToString(der)
}

func TestNewOfflineLicenseSigner(t *testing.T) {
	key := generateOfflineLicenseKey(t, elliptic.P384())
	otherKey := generateOfflineLicenseKey(t, elliptic.P384())
	encodedKey := encodeOfflineLicensePrivateKey(t, key)
	publicKeys := map[string]*ecdsa.PublicKey{testOfflineLicenseKid: &key.PublicKey}

	tts := []struct {
		name       string
		kid        string
		encodedKey string
		reason     string
	}{
		{name: "not configured", reason: "are not set"},
		{name: "missing kid", encodedKey: encodedKey, reason: "OFFLINE_LICENSE_KEY_ID is not set"},
		{name: "missing private key", kid: testOfflineLicenseKid, reason: "OFFLINE_LICENSE_PRIVATE_KEY is not set"},
		{name: "malformed private key", kid: testOfflineLicenseKid, encodedKey: "not base64!", reason: "could not decode"},
		{
			name:       "wrong curve",
			kid:        testOfflineLicenseKid,
			encodedKey: encodeOfflineLicensePrivateKey(t, generateOfflineLicenseKey(t, elliptic.P256())),
			reason:     "not a P-384",
		},
		{name: "unknown kid", kid: "unknown", encodedKey: encodedKey, reason: "not a known public key"},
		{
			name:       "mismatched key",
			kid:        testOfflineLicenseKid,
			encodedKey: encodeOfflineLicensePrivateKey(t, otherKey),
			reason:     "does not match",
		},
	}

	for _, tt := range tts {
		t.Run(tt.name, func(t *testing.T) {
			signer := newOfflineLicenseSigner(tt.kid, tt.encodedKey, publicKeys)

			err := signer.Available()
			require.ErrorIs(t, err, models.OfflineLicenseSigningUnavailableError)
			require.ErrorContains(t, err, tt.reason)

			_, err = signer.Sign(validOfflineLicenseClaims())
			require.ErrorIs(t, err, models.OfflineLicenseSigningUnavailableError)
		})
	}

	t.Run("zero value is disabled", func(t *testing.T) {
		require.ErrorIs(t, OfflineLicenseSigner{}.Available(), models.OfflineLicenseSigningUnavailableError)
	})

	t.Run("valid", func(t *testing.T) {
		signer := newOfflineLicenseSigner(testOfflineLicenseKid, encodedKey, publicKeys)

		require.NoError(t, signer.Available())
		require.Equal(t, testOfflineLicenseKid, signer.Kid())

		token, err := signer.Sign(validOfflineLicenseClaims())
		require.NoError(t, err)

		validation, err := verifyOfflineLicense(context.Background(), token, publicKeys, nil)
		require.NoError(t, err)
		require.Equal(t, models.VALID, validation.LicenseValidationCode)
	})
}

func TestNewOfflineLicenseClaims(t *testing.T) {
	signedAt := time.Date(2026, 12, 10, 15, 4, 5, 0, time.UTC)
	expiresOn := time.Date(2027, 12, 10, 13, 0, 0, 0, time.UTC)

	claims := NewOfflineLicenseClaims("id", "key", signedAt, expiresOn, dto.LicenseEntitlements{Sso: true})

	require.Equal(t, OFFLINE_LICENSE_ISSUER, claims.Issuer)
	require.Equal(t, "id", claims.ID)
	require.Equal(t, "key", claims.Key)
	require.True(t, claims.Entitlements.Sso)
	require.Equal(t, signedAt, claims.IssuedAt.Time.UTC())
	require.Equal(t, signedAt, claims.NotBefore.Time.UTC())
	require.Equal(t, time.Date(2027, 12, 10, 0, 0, 0, 0, time.UTC), claims.ExpiresAt.Time.UTC())
}
