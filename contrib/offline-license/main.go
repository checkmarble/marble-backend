// Generate signing keys and sign offline licenses.
//
//	go run ./contrib/offline-license keygen -out signing-key.txt
//	go run ./contrib/offline-license sign -signing-key signing-key.txt -kid marble-2026-01 \
//	    -expires 2027-12-31 -entitlements all
//
// Private keys are stored as a single line of base64-encoded PKCS#8 DER, the format expected by
// OFFLINE_LICENSE_PRIVATE_KEY. To convert one to and from PEM:
//
//	base64 -d signing-key.txt | openssl pkey -inform DER -out signing-key.pem
//	openssl pkey -in signing-key.pem -outform DER | base64 -w0 > signing-key.txt
package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"

	"github.com/checkmarble/marble-backend/dto"
	"github.com/checkmarble/marble-backend/infra"
)

func main() {
	if len(os.Args) < 2 {
		usage()
	}

	var err error

	switch os.Args[1] {
	case "keygen":
		err = keygen(os.Args[2:])
	case "sign":
		err = sign(os.Args[2:])
	default:
		usage()
	}

	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: offline-license <keygen|sign> [flags]")
	os.Exit(2)
}

func keygen(args []string) error {
	flags := flag.NewFlagSet("keygen", flag.ExitOnError)
	out := flags.String("out", "", "path to write the base64 PKCS#8 DER private key to")

	_ = flags.Parse(args)

	if *out == "" {
		return errors.New("-out is required")
	}

	key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		return err
	}

	privateDer, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return err
	}

	publicDer, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return err
	}

	file, err := os.OpenFile(*out, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer file.Close()

	if _, err := fmt.Fprintln(file, base64.StdEncoding.EncodeToString(privateDer)); err != nil {
		return err
	}

	fmt.Println(base64.StdEncoding.EncodeToString(publicDer))

	return nil
}

func sign(args []string) error {
	flags := flag.NewFlagSet("sign", flag.ExitOnError)
	signingKeyPath := flags.String("signing-key", "", "path to the base64 PKCS#8 DER private key")
	kid := flags.String("kid", "", "identifier of the signing key, as listed in infra/license_keys.go")
	expires := flags.String("expires", "", "last day the license is valid (YYYY-MM-DD, UTC)")
	entitlementList := flags.String("entitlements", "", "comma-separated entitlements, or \"all\"")
	id := flags.String("id", "", "license identifier, used for revocation (default: random UUID)")
	key := flags.String("key", "", "regular license key reported in telemetry (default: random)")

	_ = flags.Parse(args)

	if *signingKeyPath == "" || *kid == "" || *expires == "" {
		return errors.New("-signing-key, -kid and -expires are required")
	}

	signingKey, err := readSigningKey(*signingKeyPath)
	if err != nil {
		return err
	}

	lastDay, err := time.Parse(time.DateOnly, *expires)
	if err != nil {
		return errors.Wrap(err, "invalid -expires")
	}

	entitlements, err := parseEntitlements(*entitlementList)
	if err != nil {
		return err
	}

	if *id == "" {
		*id = uuid.NewString()
	}
	if *key == "" {
		*key = strings.ReplaceAll(uuid.NewString(), "-", "")
	}

	now := time.Now()

	claims := infra.OfflineLicenseClaims{
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    infra.OFFLINE_LICENSE_ISSUER,
			ID:        *id,
			IssuedAt:  jwt.NewNumericDate(now),
			NotBefore: jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(lastDay.AddDate(0, 0, 1)),
		},
		Key:          *key,
		Entitlements: entitlements,
	}

	token := jwt.NewWithClaims(infra.OfflineLicenseSigningMethod, claims)
	token.Header["kid"] = *kid

	signed, err := token.SignedString(signingKey)
	if err != nil {
		return err
	}

	fmt.Println(signed)

	return nil
}

func readSigningKey(path string) (*ecdsa.PrivateKey, error) {
	contents, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	return infra.ParseOfflineLicensePrivateKey(string(contents))
}

// Entitlement names are taken from the JSON tags of dto.LicenseEntitlements so they cannot drift
// from what the backend reads.
func parseEntitlements(list string) (dto.LicenseEntitlements, error) {
	known, err := entitlementNames()
	if err != nil {
		return dto.LicenseEntitlements{}, err
	}

	selected := make(map[string]bool)

	for name := range strings.SplitSeq(list, ",") {
		name = strings.TrimSpace(name)

		switch {
		case name == "":
			continue
		case name == "all":
			for _, name := range known {
				selected[name] = true
			}
		case slices.Contains(known, name):
			selected[name] = true
		default:
			return dto.LicenseEntitlements{}, errors.Newf(
				"unknown entitlement %q, expected one of: %s", name, strings.Join(known, ", "))
		}
	}

	raw, err := json.Marshal(selected)
	if err != nil {
		return dto.LicenseEntitlements{}, err
	}

	var entitlements dto.LicenseEntitlements
	if err := json.Unmarshal(raw, &entitlements); err != nil {
		return dto.LicenseEntitlements{}, err
	}

	return entitlements, nil
}

func entitlementNames() ([]string, error) {
	raw, err := json.Marshal(dto.LicenseEntitlements{})
	if err != nil {
		return nil, err
	}

	var fields map[string]bool
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}

	names := make([]string, 0, len(fields))
	for name := range fields {
		names = append(names, name)
	}

	slices.Sort(names)

	return names, nil
}
