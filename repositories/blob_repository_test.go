package repositories

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func bucketHostRepo(t *testing.T, endpoint, region string) *blobRepository {
	t.Helper()
	t.Setenv("AWS_ENDPOINT_URL", endpoint)
	t.Setenv("AWS_REGION", region)
	// Clear all Azure endpoint inputs so inherited env cannot leak into tests.
	for _, envVar := range []string{
		"AZURE_STORAGE_ACCOUNT",
		"AZURE_STORAGE_CONNECTION_STRING",
		"AZURE_STORAGEBLOB_CONNECTIONSTRING",
		"AZURE_STORAGE_DOMAIN",
		"AZURE_STORAGE_PROTOCOL",
		"AZURE_STORAGE_IS_CDN",
		"AZURE_STORAGE_IS_LOCAL_EMULATOR",
	} {
		t.Setenv(envVar, "")
	}

	return &blobRepository{}
}

func TestBucketHost_baseUrlOnly(t *testing.T) {
	r := bucketHostRepo(t, "", "")

	assert.Equal(t, []string{
		"https://s3.amazonaws.com/bucket/",
		"https://bucket.s3.amazonaws.com",
	}, r.ExtractHost("s3://bucket"))
	assert.Equal(t, []string{
		"https://storage.googleapis.com/bucket/",
		"https://bucket.storage.googleapis.com",
	}, r.ExtractHost("gs://bucket"))
	// In azblob:// URLs the host is the container; the account comes from env.
	t.Setenv("AZURE_STORAGE_ACCOUNT", "myaccount")
	assert.Equal(t, []string{"https://myaccount.blob.core.windows.net"}, r.ExtractHost("azblob://documents"))
}

func TestBucketHost_azureAccountResolution(t *testing.T) {
	r := bucketHostRepo(t, "", "")

	// Query param wins over env.
	t.Setenv("AZURE_STORAGE_ACCOUNT", "envaccount")
	assert.Equal(t, []string{"https://paramaccount.blob.core.windows.net"},
		r.ExtractHost("azblob://documents?storage_account=paramaccount"))

	// Connection string AccountName is used when no env/param.
	t.Setenv("AZURE_STORAGE_ACCOUNT", "")
	t.Setenv("AZURE_STORAGE_CONNECTION_STRING", "DefaultEndpointsProtocol=https;AccountName=csaccount;AccountKey=abc")
	assert.Equal(t, []string{"https://csaccount.blob.core.windows.net"}, r.ExtractHost("azblob://documents"))

	// Custom domain via query param.
	t.Setenv("AZURE_STORAGE_CONNECTION_STRING", "")
	t.Setenv("AZURE_STORAGE_ACCOUNT", "myaccount")
	assert.Equal(t, []string{"https://myaccount.custom.domain.example"},
		r.ExtractHost("azblob://documents?domain=custom.domain.example"))

	// Unresolvable account (e.g. DefaultAzureCredential): fail closed.
	t.Setenv("AZURE_STORAGE_ACCOUNT", "")
	assert.Nil(t, r.ExtractHost("azblob://documents"))
}

func TestBucketHost_s3_overrideUrlOnly(t *testing.T) {
	r := bucketHostRepo(t, "", "")

	assert.Equal(t, []string{"local.lan:3000", "local.lan:3000/bucket/"}, r.ExtractHost("s3://bucket?endpoint=local.lan:3000"))
	// A public-cloud endpoint is never used bare, only bucket-scoped (both styles).
	assert.Equal(t, []string{
		"https://s3.us-west-1.amazonaws.com/bucket/",
		"https://bucket.s3.us-west-1.amazonaws.com",
	}, r.ExtractHost("s3://bucket?endpoint=https://s3.us-west-1.amazonaws.com&region=us-west-1&use_path_style=true"))
	assert.Equal(t, []string{
		"https://s3.amazonaws.com/bucket/",
		"https://bucket.s3.amazonaws.com",
		"https://s3.us-west-1.amazonaws.com/bucket/",
		"https://bucket.s3.us-west-1.amazonaws.com",
	}, r.ExtractHost("s3://bucket?region=us-west-1"))
}

func TestBucketHost_s3_overrideEnvvar(t *testing.T) {
	r := bucketHostRepo(t, "http://local.lan:3000", "")

	assert.Equal(t, []string{
		"http://local.lan:3000",
		"http://local.lan:3000/bucket/",
		"http://bucket.local.lan:3000",
	}, r.ExtractHost("s3://bucket"))

	r = bucketHostRepo(t, "", "eu-central-1")

	assert.Equal(t, []string{
		"https://s3.amazonaws.com/bucket/",
		"https://bucket.s3.amazonaws.com",
		"https://s3.eu-central-1.amazonaws.com/bucket/",
		"https://bucket.s3.eu-central-1.amazonaws.com",
	}, r.ExtractHost("s3://bucket"))
}
