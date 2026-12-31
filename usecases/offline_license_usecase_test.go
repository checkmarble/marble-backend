package usecases

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/guregu/null/v5"
	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/infra"
	"github.com/checkmarble/marble-backend/mocks"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/repositories"
	"github.com/checkmarble/marble-backend/utils"
)

const testOfflineLicenseKid = "test-kid"

type fakeOfflineLicenseRepository struct {
	licenses        map[string]models.License
	offlineLicenses map[string]models.OfflineLicense
}

func (r *fakeOfflineLicenseRepository) GetLicenseById(_ context.Context, _ repositories.Executor, id string) (models.License, error) {
	license, ok := r.licenses[id]
	if !ok {
		return models.License{}, models.NotFoundError
	}

	return license, nil
}

func (r *fakeOfflineLicenseRepository) ListLicenses(context.Context, repositories.Executor) ([]models.License, error) {
	return nil, nil
}

func (r *fakeOfflineLicenseRepository) CreateLicense(context.Context, repositories.Executor, models.License) error {
	return nil
}

func (r *fakeOfflineLicenseRepository) UpdateLicense(context.Context, repositories.Executor, models.UpdateLicenseInput) error {
	return nil
}

func (r *fakeOfflineLicenseRepository) ListOfflineLicenses(_ context.Context, _ repositories.Executor, licenseId uuid.UUID) ([]models.OfflineLicense, error) {
	licenses := make([]models.OfflineLicense, 0)

	for _, license := range r.offlineLicenses {
		if license.LicenseId == licenseId.String() {
			licenses = append(licenses, license)
		}
	}

	return licenses, nil
}

func (r *fakeOfflineLicenseRepository) CreateOfflineLicense(_ context.Context, _ repositories.Executor, license models.OfflineLicense) error {
	r.offlineLicenses[license.Id] = license

	return nil
}

type fakeLicenseSecurity struct {
	signErr error
	userId  *string
}

func (s fakeLicenseSecurity) ListLicenses(context.Context) error  { return nil }
func (s fakeLicenseSecurity) CreateLicense(context.Context) error { return nil }
func (s fakeLicenseSecurity) UpdateLicense(context.Context) error { return nil }

func (s fakeLicenseSecurity) SignOfflineLicense(context.Context) error {
	return s.signErr
}

func (s fakeLicenseSecurity) UserId() *string {
	return s.userId
}

type fakeOfflineLicenseSigner struct {
	kid string
	key *ecdsa.PrivateKey
}

func (s fakeOfflineLicenseSigner) Available() error {
	return nil
}

func (s fakeOfflineLicenseSigner) Kid() string {
	return s.kid
}

func (s fakeOfflineLicenseSigner) Sign(claims infra.OfflineLicenseClaims) (string, error) {
	return infra.SignOfflineLicense(s.key, s.kid, claims)
}

type offlineLicenseFixture struct {
	usecase    ProtectedLicenseUseCase
	repository *fakeOfflineLicenseRepository
	key        *ecdsa.PrivateKey
	userId     uuid.UUID
}

func newOfflineLicenseFixture(t *testing.T, licenses ...models.License) offlineLicenseFixture {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	require.NoError(t, err)

	repository := &fakeOfflineLicenseRepository{
		licenses:        make(map[string]models.License),
		offlineLicenses: make(map[string]models.OfflineLicense),
	}
	for _, license := range licenses {
		repository.licenses[license.Id] = license
	}

	executorFactory := new(mocks.ExecutorFactory)
	executorFactory.On("NewExecutor").Return(new(mocks.Executor))

	userId := uuid.New()

	return offlineLicenseFixture{
		usecase: ProtectedLicenseUseCase{
			executorFactory:      executorFactory,
			enforceSecurity:      fakeLicenseSecurity{userId: utils.Ptr(userId.String())},
			licenseRepository:    repository,
			offlineLicenseSigner: fakeOfflineLicenseSigner{kid: testOfflineLicenseKid, key: key},
		},
		repository: repository,
		key:        key,
		userId:     userId,
	}
}

func (f offlineLicenseFixture) parse(t *testing.T, token string) infra.OfflineLicenseClaims {
	t.Helper()

	var claims infra.OfflineLicenseClaims

	_, err := jwt.ParseWithClaims(token, &claims, func(*jwt.Token) (any, error) {
		return &f.key.PublicKey, nil
	})
	require.NoError(t, err)

	return claims
}

func today() time.Time {
	return time.Now().UTC().Truncate(24 * time.Hour)
}

func parentLicense(expiration time.Time) models.License {
	return models.License{
		Id:                  uuid.NewString(),
		Key:                 "parent-key",
		ExpirationDate:      expiration,
		LicenseEntitlements: models.LicenseEntitlements{Sso: true, Workflows: true},
	}
}

func TestCreateOfflineLicense(t *testing.T) {
	ctx := context.Background()

	t.Run("defaults to one year and the parent entitlements", func(t *testing.T) {
		parent := parentLicense(today().AddDate(3, 0, 0))
		f := newOfflineLicenseFixture(t, parent)

		signed, err := f.usecase.CreateOfflineLicense(ctx, models.CreateOfflineLicenseInput{LicenseId: uuid.MustParse(parent.Id)})
		require.NoError(t, err)

		require.Equal(t, today().AddDate(1, 0, 0), signed.ExpirationDate)
		require.Equal(t, parent.LicenseEntitlements, signed.LicenseEntitlements)
		require.Equal(t, testOfflineLicenseKid, signed.Kid)
		require.Equal(t, f.userId, signed.SignedBy)
		require.Contains(t, f.repository.offlineLicenses, signed.Id)

		claims := f.parse(t, signed.Token)

		require.Equal(t, signed.Id, claims.ID)
		require.Equal(t, parent.Key, claims.Key)
		require.True(t, claims.Entitlements.Sso)
		require.True(t, claims.Entitlements.Workflows)
		require.False(t, claims.Entitlements.Analytics)
		require.Equal(t, today().AddDate(1, 0, 0), claims.ExpiresAt.Time.UTC())
	})

	t.Run("default expiry is capped at the parent expiration", func(t *testing.T) {
		parent := parentLicense(today().AddDate(0, 2, 0).Add(12 * time.Hour))
		f := newOfflineLicenseFixture(t, parent)

		signed, err := f.usecase.CreateOfflineLicense(ctx, models.CreateOfflineLicenseInput{LicenseId: uuid.MustParse(parent.Id)})
		require.NoError(t, err)

		require.Equal(t, today().AddDate(0, 2, 0), signed.ExpirationDate)
		require.False(t, f.parse(t, signed.Token).ExpiresAt.After(parent.ExpirationDate))
	})

	t.Run("explicit expiry can match the parent expiration", func(t *testing.T) {
		parent := parentLicense(today().AddDate(0, 6, 0))
		f := newOfflineLicenseFixture(t, parent)

		signed, err := f.usecase.CreateOfflineLicense(ctx, models.CreateOfflineLicenseInput{
			LicenseId:      uuid.MustParse(parent.Id),
			ExpirationDate: null.TimeFrom(parent.ExpirationDate),
		})
		require.NoError(t, err)

		require.Equal(t, parent.ExpirationDate, f.parse(t, signed.Token).ExpiresAt.Time.UTC())
	})

	t.Run("overrides expiry and entitlements", func(t *testing.T) {
		parent := parentLicense(today().AddDate(3, 0, 0))
		f := newOfflineLicenseFixture(t, parent)
		expirationDate := today().AddDate(0, 6, 0)
		entitlements := models.LicenseEntitlements{Analytics: true}

		signed, err := f.usecase.CreateOfflineLicense(ctx, models.CreateOfflineLicenseInput{
			LicenseId:           uuid.MustParse(parent.Id),
			ExpirationDate:      null.TimeFrom(expirationDate),
			LicenseEntitlements: null.ValueFrom(entitlements),
		})
		require.NoError(t, err)

		require.Equal(t, expirationDate, signed.ExpirationDate)
		require.Equal(t, entitlements, signed.LicenseEntitlements)

		claims := f.parse(t, signed.Token)

		require.True(t, claims.Entitlements.Analytics)
		require.False(t, claims.Entitlements.Sso)
	})

	t.Run("rejections", func(t *testing.T) {
		valid := parentLicense(today().AddDate(1, 0, 0))

		suspended := parentLicense(today().AddDate(1, 0, 0))
		suspended.SuspendedAt = null.TimeFrom(time.Now())

		expired := parentLicense(time.Now().Add(-time.Hour))
		expiresTonight := parentLicense(today().Add(23 * time.Hour))

		tts := []struct {
			name  string
			input models.CreateOfflineLicenseInput
			err   error
		}{
			{name: "unknown license", input: models.CreateOfflineLicenseInput{LicenseId: uuid.New()}, err: models.NotFoundError},
			{name: "suspended", input: models.CreateOfflineLicenseInput{LicenseId: uuid.MustParse(suspended.Id)}, err: models.BadParameterError},
			{name: "expired", input: models.CreateOfflineLicenseInput{LicenseId: uuid.MustParse(expired.Id)}, err: models.BadParameterError},
			{name: "parent expires today", input: models.CreateOfflineLicenseInput{LicenseId: uuid.MustParse(expiresTonight.Id)}, err: models.BadParameterError},
			{
				name:  "expiry in the past",
				input: models.CreateOfflineLicenseInput{LicenseId: uuid.MustParse(valid.Id), ExpirationDate: null.TimeFrom(today().AddDate(0, 0, -1))},
				err:   models.BadParameterError,
			},
			{
				name:  "expiry today",
				input: models.CreateOfflineLicenseInput{LicenseId: uuid.MustParse(valid.Id), ExpirationDate: null.TimeFrom(today())},
				err:   models.BadParameterError,
			},
			{
				name:  "expiry after parent",
				input: models.CreateOfflineLicenseInput{LicenseId: uuid.MustParse(valid.Id), ExpirationDate: null.TimeFrom(today().AddDate(1, 0, 1))},
				err:   models.BadParameterError,
			},
		}

		for _, tt := range tts {
			t.Run(tt.name, func(t *testing.T) {
				f := newOfflineLicenseFixture(t, valid, suspended, expired, expiresTonight)

				_, err := f.usecase.CreateOfflineLicense(ctx, tt.input)
				require.ErrorIs(t, err, tt.err)
				require.Empty(t, f.repository.offlineLicenses)
			})
		}
	})

	t.Run("signing unavailable", func(t *testing.T) {
		parent := parentLicense(today().AddDate(1, 0, 0))
		f := newOfflineLicenseFixture(t, parent)
		f.usecase.offlineLicenseSigner = infra.OfflineLicenseSigner{}

		_, err := f.usecase.CreateOfflineLicense(ctx, models.CreateOfflineLicenseInput{LicenseId: uuid.MustParse(parent.Id)})
		require.ErrorIs(t, err, models.OfflineLicenseSigningUnavailableError)
	})

	t.Run("not allowed", func(t *testing.T) {
		parent := parentLicense(today().AddDate(1, 0, 0))
		f := newOfflineLicenseFixture(t, parent)
		f.usecase.enforceSecurity = fakeLicenseSecurity{signErr: models.ForbiddenError}

		_, err := f.usecase.CreateOfflineLicense(ctx, models.CreateOfflineLicenseInput{LicenseId: uuid.MustParse(parent.Id)})
		require.ErrorIs(t, err, models.ForbiddenError)
	})

	t.Run("requires a user", func(t *testing.T) {
		parent := parentLicense(today().AddDate(1, 0, 0))
		f := newOfflineLicenseFixture(t, parent)
		f.usecase.enforceSecurity = fakeLicenseSecurity{}

		_, err := f.usecase.CreateOfflineLicense(ctx, models.CreateOfflineLicenseInput{LicenseId: uuid.MustParse(parent.Id)})
		require.ErrorIs(t, err, models.ForbiddenError)
	})
}

func TestListOfflineLicenses(t *testing.T) {
	ctx := context.Background()
	parent := parentLicense(today().AddDate(2, 0, 0))
	f := newOfflineLicenseFixture(t, parent)

	signed, err := f.usecase.CreateOfflineLicense(ctx, models.CreateOfflineLicenseInput{LicenseId: uuid.MustParse(parent.Id)})
	require.NoError(t, err)

	f.usecase.offlineLicenseSigner = infra.OfflineLicenseSigner{}

	licenses, err := f.usecase.ListOfflineLicenses(ctx, uuid.MustParse(parent.Id))
	require.NoError(t, err)
	require.Equal(t, []models.OfflineLicense{signed}, licenses)
	require.NotEmpty(t, licenses[0].Token)

	_, err = f.usecase.ListOfflineLicenses(ctx, uuid.New())
	require.ErrorIs(t, err, models.NotFoundError)
}
