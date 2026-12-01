package models

type IdentityClaims interface {
	GetIssuer() string
	GetSubject() string
	GetEmail() string
	GetProfile() *IdentityUpdatableClaims
	GetUsedSecondFactor() bool
	GetSecondFactorExempt() bool
}

type IdentityUpdatableClaims struct {
	Firstname string
	Lastname  string
	Picture   string
}

type FirebaseIdentity struct {
	Issuer           string
	Subject          string
	Email            string
	Picture          string
	UsedSecondFactor bool
	// Federated is set when the user signed in through an external provider,
	// which handles its own second factor.
	Federated bool
}

func (i FirebaseIdentity) GetIssuer() string {
	return i.Issuer
}

func (i FirebaseIdentity) GetSubject() string {
	return i.Subject
}

func (i FirebaseIdentity) GetProfile() *IdentityUpdatableClaims {
	return &IdentityUpdatableClaims{
		Picture: i.Picture,
	}
}

func (i FirebaseIdentity) GetEmail() string {
	return i.Email
}

func (i FirebaseIdentity) GetUsedSecondFactor() bool {
	return i.UsedSecondFactor
}

func (i FirebaseIdentity) GetSecondFactorExempt() bool {
	return i.Federated
}

type OidcIdentity struct {
	Issuer        string `json:"iss"`         //nolint:tagliatelle
	Subject       string `json:"sub"`         //nolint:tagliatelle
	Firstname     string `json:"given_name"`  //nolint:tagliatelle
	Lastname      string `json:"family_name"` //nolint:tagliatelle
	Email         string `json:"email"`
	EmailVerified bool   `json:"email_verified"`
	Picture       string `json:"picture"`

	SkipEmailVerify bool `json:"-"`
}

func (i OidcIdentity) GetIssuer() string {
	return i.Issuer
}

func (i OidcIdentity) GetSubject() string {
	return i.Subject
}

func (i OidcIdentity) GetProfile() *IdentityUpdatableClaims {
	return &IdentityUpdatableClaims{
		Firstname: i.Firstname,
		Lastname:  i.Lastname,
		Picture:   i.Picture,
	}
}

func (i OidcIdentity) GetEmail() string {
	if !i.SkipEmailVerify && !i.EmailVerified {
		return ""
	}
	return i.Email
}

func (i OidcIdentity) GetUsedSecondFactor() bool {
	return false
}

func (i OidcIdentity) GetSecondFactorExempt() bool {
	return true
}

type ApiKeyIdentity struct {
	Issuer string
}

func (i ApiKeyIdentity) GetIssuer() string {
	return "marble"
}

func (i ApiKeyIdentity) GetSubject() string {
	return ""
}

func (i ApiKeyIdentity) GetProfile() *IdentityUpdatableClaims {
	return nil
}

func (i ApiKeyIdentity) GetEmail() string {
	return ""
}

func (i ApiKeyIdentity) GetUsedSecondFactor() bool {
	return false
}

func (i ApiKeyIdentity) GetSecondFactorExempt() bool {
	return true
}
