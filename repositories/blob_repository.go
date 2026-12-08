package repositories

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/sas"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/checkmarble/marble-backend/infra"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/utils"
	"github.com/gabriel-vasile/mimetype"
	"golang.org/x/oauth2/google"

	credentials "cloud.google.com/go/iam/credentials/apiv1"
	"cloud.google.com/go/iam/credentials/apiv1/credentialspb"
	"cloud.google.com/go/storage"
	"github.com/cockroachdb/errors"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"gocloud.dev/blob"
	_ "gocloud.dev/blob/azureblob"
	_ "gocloud.dev/blob/fileblob"
	"gocloud.dev/blob/gcsblob"
	_ "gocloud.dev/blob/s3blob"
	"gocloud.dev/gcp"
	"google.golang.org/api/compute/v1"
)

const (
	signedUrlExpiry = 1 * time.Hour
	// below: placeholder file url for local testing, url valid for 3 years from 2025/06/02
	placeholderFileUrl = "https://storage.googleapis.com/case-manager-tokyo-country-381508/54624b1f-aac3-4d3c-8fee-75db36436e12/5fd7bbee-b2df-4bc1-9ce8-e218e607c352/d9077dda-7836-45bd-bfde-0c8a3a0c0ad9?Expires=1843502367&GoogleAccessId=local-test-file-signature%40tokyo-country-381508.iam.gserviceaccount.com&Signature=X0FE6jtcJ56p%2B9kNpigxCFyKS5%2FfTVDPUx5Q6qLAQ2Zd1hmQjXEVEjSkLYcCtDGrDfNThkPY9vYCWNPL%2FptVofW5fJ4F1ZVfVUNFVYwhpshiRLBidzLNK7r4Jj%2BwM3wVQTioP4Ms1OUWbENRLdmQ8rPix2n8vyAmzB460oEgdHfva0Q9GrJXCWHQaXgNzj4VZGF7As3nVHQ9ql6n8MUHZNy3y%2BWgLomHZpoFVN5DsfZHIg4HzyWn6z7OgQWkyRm0Nl%2FAXE2gz0UoOnh0j1cblyMinU9KakXjcg5O5p3hswvsGnITm4dzJZEoEkasbnhcH2eTnZwVrB5HGWxzWURtpQ%3D%3D"
)

type BlobRepository interface {
	GetBlobAttributes(ctx context.Context, bucketUrl, key string) (blob.Attributes, error)
	GetBlob(ctx context.Context, bucketUrl, key string, opts ...GetBlobOption) (models.Blob, error)
	OpenStream(ctx context.Context, bucketUrl, key string, fileName string) (io.WriteCloser, error)
	OpenStreamWithOptions(ctx context.Context, bucketUrl, key string, opts *blob.WriterOptions) (io.WriteCloser, error)
	RawBucket(ctx context.Context, bucketUrl string) (*blob.Bucket, error)
	DeleteFile(ctx context.Context, bucketUrl, key string) error
	GenerateSignedUrl(ctx context.Context, bucketUrl, key string) (string, error)
	GenerateWriteSignedUrl(ctx context.Context, bucketUrl, key string, expiry time.Duration, hostOverride string) (string, error)
	GetContentType(ctx context.Context, bucketUrl, key string) string

	ExtractHost(bucketUrl string) []string
}

type blobRepository struct {
	buckets   map[string]*blob.Bucket
	m         sync.Mutex
	gcpConfig infra.GcpConfig
}

func NewBlobRepository(gcpConfig infra.GcpConfig) BlobRepository {
	return &blobRepository{
		buckets:   make(map[string]*blob.Bucket),
		gcpConfig: gcpConfig,
	}
}

func (repository *blobRepository) openBlobBucket(ctx context.Context, bucketUrl string) (*blob.Bucket, error) {
	tracer := utils.OpenTelemetryTracerFromContext(ctx)
	if os.Getenv("DEBUG_BLOB_TRACE") == "true" {
		newCtx, span := tracer.Start(
			ctx,
			"repositories.BlobRepository.openBlobBucket",
			trace.WithAttributes(attribute.String("bucket", bucketUrl)),
		)
		defer span.End()
		ctx = newCtx
	}

	repository.m.Lock()
	defer repository.m.Unlock()

	if repository.buckets[bucketUrl] == nil {
		var bucket *blob.Bucket
		// adapt bucket url with additional values from env variables in the GCS case
		url, err := url.Parse(bucketUrl)
		if err != nil {
			return nil, errors.Wrapf(err, "failed to parse bucket url %s", bucketUrl)
		}
		switch url.Scheme {
		case "gs":
			// in the GCS case, we need to set those values in the url
			creds, err := google.FindDefaultCredentials(ctx, compute.CloudPlatformScope)
			if err != nil {
				return nil, err
			}
			client, err := gcp.NewHTTPClient(gcp.DefaultTransport(), gcp.CredentialsTokenSource(creds))
			if err != nil {
				return nil, err
			}

			bucket, err = gcsblob.OpenBucket(ctx, client, url.Host, &gcsblob.Options{
				GoogleAccessID: repository.gcpConfig.PrincipalEmail,
				MakeSignBytes: func(requestCtx context.Context) gcsblob.SignBytesFunc {
					return func(p []byte) ([]byte, error) {
						signClient, err := credentials.NewIamCredentialsClient(ctx)
						if err != nil {
							return nil, err
						}

						resp, err := signClient.SignBlob(requestCtx, &credentialspb.SignBlobRequest{
							Name:    repository.gcpConfig.PrincipalEmail,
							Payload: p,
						})
						if err != nil {
							return nil, err
						}

						return resp.GetSignedBlob(), nil
					}
				},
			})
			if err != nil {
				return nil, err
			}
		case "s3":
			p := url.Query()
			p.Set("awssdk", "v2")

			// disableSSL became disable_https
			if p.Get("disableSSL") != "" {
				p.Set("disable_https", p.Get("disableSSL"))
				p.Del("disableSSL")
			}
			// s3ForcePathStyle became use_path_style
			// gocloud provides a legacy parameter for the former, but I'd rather we don't rely on it
			if p.Get("s3ForcePathStyle") != "" {
				p.Set("use_path_style", p.Get("s3ForcePathStyle"))
				p.Del("s3ForcePathStyle")
			}

			url.RawQuery = p.Encode()

			bucket, err = blob.OpenBucket(ctx, url.String())
			if err != nil {
				return nil, errors.Wrapf(err, "failed to open bucket %s", bucketUrl)
			}
		default:
			bucket, err = blob.OpenBucket(ctx, bucketUrl)
			if err != nil {
				return nil, errors.Wrapf(err, "failed to open bucket %s", bucketUrl)
			}
		}

		ok, err := bucket.IsAccessible(ctx)
		if err != nil {
			return nil, errors.Wrapf(err, "failed to check bucket accessibility %s", bucketUrl)
		} else if !ok {
			return nil, errors.Newf("bucket %s is not accessible", bucketUrl)
		}

		repository.buckets[bucketUrl] = bucket
	}
	return repository.buckets[bucketUrl], nil
}

type getBlobOptions struct {
	BeginOffset int64
	EndOffset   int64
}

type GetBlobOption func(*getBlobOptions)

func WithBeginOffset(offset int64) GetBlobOption {
	return func(opts *getBlobOptions) {
		opts.BeginOffset = offset
	}
}

func WithEndOffset(offset int64) GetBlobOption {
	return func(opts *getBlobOptions) {
		opts.EndOffset = offset
	}
}

func (repository *blobRepository) GetBlobAttributes(ctx context.Context, bucketUrl, key string) (blob.Attributes, error) {
	bucket, err := repository.openBlobBucket(ctx, bucketUrl)
	if err != nil {
		return blob.Attributes{}, err
	}

	attrs, err := bucket.Attributes(ctx, key)
	if err != nil {
		return blob.Attributes{}, err
	}

	return *attrs, nil
}

func (repository *blobRepository) GetBlob(ctx context.Context, bucketUrl, key string, opts ...GetBlobOption) (models.Blob, error) {
	tracer := utils.OpenTelemetryTracerFromContext(ctx)
	ctx, span := tracer.Start(
		ctx,
		"repositories.BlobRepository.GetBlob",
		trace.WithAttributes(attribute.String("bucket", bucketUrl)),
		trace.WithAttributes(attribute.String("key", key)),
	)
	defer span.End()

	bucket, err := repository.openBlobBucket(ctx, bucketUrl)
	if err != nil {
		return models.Blob{}, err
	}

	ctx, span = tracer.Start(
		ctx,
		"repositories.BlobRepository.GetFile - file reader",
	)
	defer span.End()

	ok, err := bucket.Exists(ctx, key)
	if err != nil {
		return models.Blob{}, errors.Wrapf(err, "failed to check if file %s exists in bucket %s", key, bucketUrl)
	} else if !ok {
		return models.Blob{}, errors.Wrapf(
			models.NotFoundError,
			"file %s does not exist in bucket %s", key, bucketUrl,
		)
	}

	getBlobOptions := &getBlobOptions{}
	for _, opt := range opts {
		opt(getBlobOptions)
	}
	beginOffset := getBlobOptions.BeginOffset
	endOffset := int64(-1)
	if getBlobOptions.EndOffset != 0 {
		endOffset = getBlobOptions.EndOffset
	}

	reader, err := bucket.NewRangeReader(ctx, key, beginOffset, endOffset, nil)
	if err != nil {
		return models.Blob{}, errors.Wrapf(err, "failed to read blob %s/%s", bucketUrl, key)
	}

	return models.Blob{FileName: key, ReadCloser: reader}, nil
}

func (repository *blobRepository) OpenStream(ctx context.Context, bucketUrl, key string, fileName string) (io.WriteCloser, error) {
	bucket, err := repository.openBlobBucket(ctx, bucketUrl)
	if err != nil {
		return nil, err
	}

	return bucket.NewWriter(ctx, key, &blob.WriterOptions{
		ContentDisposition: fmt.Sprintf("attachment; filename=\"%s\"", fileName),
	})
}

func (repository *blobRepository) OpenStreamWithOptions(ctx context.Context, bucketUrl, key string, opts *blob.WriterOptions) (io.WriteCloser, error) {
	bucket, err := repository.openBlobBucket(ctx, bucketUrl)
	if err != nil {
		return nil, err
	}

	return bucket.NewWriter(ctx, key, opts)
}

func (repository *blobRepository) RawBucket(ctx context.Context, bucketUrl string) (*blob.Bucket, error) {
	return repository.openBlobBucket(ctx, bucketUrl)
}

func (repository *blobRepository) DeleteFile(ctx context.Context, bucketUrl, key string) error {
	bucket, err := repository.openBlobBucket(ctx, bucketUrl)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(ctx, time.Second*10)
	defer cancel()

	return bucket.Delete(ctx, key)
}

func (repository *blobRepository) GenerateSignedUrl(ctx context.Context, bucketUrl, key string) (string, error) {
	if strings.HasPrefix(bucketUrl, "file://") {
		logger := utils.LoggerFromContext(ctx)
		logger.Warn("Signed URL generation is not supported with a file bucket. Please use a GCS, S3 or Azure bucket instead. Returning a placeholder URL instead.")
		// placeholder file url for local testing, url valid for 3 years from 2025/06/02
		return placeholderFileUrl, nil
	}

	bucket, err := repository.openBlobBucket(ctx, bucketUrl)
	if err != nil {
		return "", err
	}

	return bucket.SignedURL(
		ctx,
		key,
		&blob.SignedURLOptions{
			Method: http.MethodGet,
			Expiry: signedUrlExpiry,
		})
}

func (repository *blobRepository) GenerateWriteSignedUrl(ctx context.Context, bucketUrl, key string, expiry time.Duration, hostOverride string) (string, error) {
	if strings.HasPrefix(bucketUrl, "file://") {
		logger := utils.LoggerFromContext(ctx)
		logger.Warn("Signed URL generation is not supported with a file bucket. Please use a GCS, S3 or Azure bucket instead. Returning a placeholder URL instead.")
		// placeholder file url for local testing, url valid for 3 years from 2025/06/02
		return placeholderFileUrl, nil
	}

	bucket, err := repository.openBlobBucket(ctx, bucketUrl)
	if err != nil {
		return "", err
	}

	opts := blob.SignedURLOptions{
		Method: http.MethodPut,
		Expiry: expiry,
	}

	opts.BeforeSign = func(asFunc func(any) bool) error {
		var s3Writer *s3.PutObjectInput
		var gcsWriter *storage.SignedURLOptions
		var azWriter *sas.BlobPermissions

		if asFunc(&s3Writer) {
			s3Writer.IfNoneMatch = new("*")
			s3Writer.ContentType = new("text/csv")
		}
		if asFunc(&gcsWriter) {
			gcsWriter.Headers = []string{"x-goog-if-generation-match:0"}
			gcsWriter.ContentType = "text/csv"

			if len(hostOverride) > 0 {
				gcsWriter.Hostname = hostOverride
			}
		}
		if asFunc(&azWriter) {
			azWriter.Create = true
			azWriter.Write = false
		}

		return nil
	}

	return bucket.SignedURL(
		ctx,
		key,
		&opts,
	)
}

func (repository *blobRepository) GetContentType(ctx context.Context, bucketUrl, key string) string {
	bucket, err := repository.openBlobBucket(ctx, bucketUrl)
	if err != nil {
		return ""
	}

	attrs, err := bucket.Attributes(ctx, key)
	if err != nil {
		return ""
	}

	mime := mimetype.Lookup(attrs.ContentType)

	return mime.String()
}

// publicCloudSuffixes are host suffixes of public cloud storage providers.
// A bare endpoint under one of these would allow any bucket on that provider
// in the CSP, so it must never be used unscoped.
var publicCloudSuffixes = []string{
	".amazonaws.com",
	".storage.googleapis.com",
	"storage.googleapis.com",
	".blob.core.windows.net",
	".digitaloceanspaces.com",
	".backblazeb2.com",
	".cloudflarestorage.com",
}

func isPublicCloudHost(host string) bool {
	host = strings.ToLower(host)
	host = strings.Split(host, ":")[0] // strip port
	for _, suffix := range publicCloudSuffixes {
		if strings.HasSuffix(host, suffix) {
			return true
		}
	}
	return false
}

// azureServiceEndpoint resolves the Azure Blob service endpoint for a bucket
// URL the same way gocloud's azblob URLOpener does: account from the
// storage_account query param, else AZURE_STORAGE_ACCOUNT, else AccountName in
// the connection string; domain and protocol from query params, else env, else
// connection-string EndpointSuffix / DefaultEndpointsProtocol, else defaults.
// Returns e.g. "https://myaccount.blob.core.windows.net", or "" when the
// account cannot be resolved (e.g. DefaultAzureCredential) — callers must
// treat that as "no CSP entry" (fail closed).
func azureServiceEndpoint(u *url.URL) string {
	q := u.Query()
	account := q.Get("storage_account")
	protocol := q.Get("protocol")
	domain := q.Get("domain")
	// Env defaults first; a present query param (including "false") overrides.
	isCDN, _ := strconv.ParseBool(os.Getenv("AZURE_STORAGE_IS_CDN"))
	isLocalEmulator, _ := strconv.ParseBool(os.Getenv("AZURE_STORAGE_IS_LOCAL_EMULATOR"))
	if v := q.Get("cdn"); v != "" {
		isCDN, _ = strconv.ParseBool(v)
	}
	if v := q.Get("localemu"); v != "" {
		isLocalEmulator, _ = strconv.ParseBool(v)
	}

	if account == "" {
		account = os.Getenv("AZURE_STORAGE_ACCOUNT")
	}
	if protocol == "" {
		protocol = os.Getenv("AZURE_STORAGE_PROTOCOL")
	}
	if domain == "" {
		domain = os.Getenv("AZURE_STORAGE_DOMAIN")
	}

	// The connection string can also carry AccountName, DefaultEndpointsProtocol
	// and EndpointSuffix.
	for _, envVar := range []string{"AZURE_STORAGE_CONNECTION_STRING", "AZURE_STORAGEBLOB_CONNECTIONSTRING"} {
		cs := os.Getenv(envVar)
		if cs == "" {
			continue
		}
		for _, kv := range strings.Split(cs, ";") {
			parts := strings.SplitN(kv, "=", 2)
			if len(parts) != 2 {
				continue
			}
			key, val := strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
			switch {
			case account == "" && strings.EqualFold(key, "AccountName"):
				account = val
			case protocol == "" && strings.EqualFold(key, "DefaultEndpointsProtocol"):
				protocol = val
			case domain == "" && strings.EqualFold(key, "EndpointSuffix"):
				domain = val
			}
		}
	}

	if account == "" {
		// Account not derivable from the URL or env (e.g. DefaultAzureCredential
		// via managed identity): fail closed, no CSP entry.
		return ""
	}
	if domain == "" {
		domain = "blob.core.windows.net"
	}
	if protocol == "" {
		protocol = "https"
	}

	// Local emulator / localhost: path-style, account in the path. Trailing
	// slash so the CSP source prefix-matches paths beneath the account.
	if isLocalEmulator || strings.HasPrefix(domain, "localhost") || strings.HasPrefix(domain, "127.0.0.1") {
		return fmt.Sprintf("%s://%s/%s/", protocol, domain, account)
	}
	// CDN: the service URL has no account part.
	if isCDN {
		return fmt.Sprintf("%s://%s", protocol, domain)
	}
	return fmt.Sprintf("%s://%s.%s", protocol, account, domain)
}

func (repository *blobRepository) ExtractHost(bucketUrl string) []string {
	u, err := url.Parse(bucketUrl)
	if err != nil {
		return nil
	}

	switch u.Scheme {
	case "gs", "gcs":
		// Scope the CSP source to this specific bucket, not the whole host:
		// a bare storage.googleapis.com would let any public GCS bucket receive
		// image requests from the app (data exfiltration channel). Signed URLs
		// are served both path-style and virtual-hosted style.
		bucket := u.Host
		// Trailing slash on the path so the source prefix-matches under both
		// CSP2 and CSP3 path-matching rules.
		return []string{
			"https://storage.googleapis.com/" + bucket + "/",
			"https://" + bucket + ".storage.googleapis.com",
		}
	case "azblob":
		// Scope to the specific storage account instead of all of Azure Blob.
		// Note: in azblob:// URLs the host is the *container*; the account and
		// domain come from query params / env, mirroring gocloud's URLOpener.
		// Empty endpoint = unresolvable account: fail closed with no entry.
		if endpoint := azureServiceEndpoint(u); endpoint != "" {
			return []string{endpoint}
		}
		return nil
	case "s3":
		endpoint := u.Query().Get("endpoint")
		if ep := os.Getenv("AWS_ENDPOINT_URL"); endpoint == "" && ep != "" {
			endpoint = ep
		}
		if endpoint != "" {
			// An explicit endpoint is not necessarily self-hosted: it can be a
			// public cloud endpoint (e.g. a regional S3 URL). Always scope to the
			// bucket (path-style and virtual-hosted); only keep the bare endpoint
			// for endpoints that are clearly not a public cloud host.
			// Join endpoint path and bucket with exactly one separator.
			hosts := []string{strings.TrimSuffix(endpoint, "/") + "/" + u.Host + "/"}
			ep, err := url.Parse(endpoint)
			if err == nil && ep.Host == "" && !strings.Contains(endpoint, "://") {
				// scheme-less endpoint ("local.lan:3000"): parse as host
				ep, _ = url.Parse("//" + endpoint)
			}
			if err == nil && ep != nil && ep.Host != "" {
				if ep.Scheme != "" {
					hosts = append(hosts, fmt.Sprintf("%s://%s.%s", ep.Scheme, u.Host, ep.Host))
				}
				if !isPublicCloudHost(ep.Host) {
					hosts = append([]string{endpoint}, hosts...)
				}
			}
			return hosts
		}

		region := u.Query().Get("region")
		if r := os.Getenv("AWS_REGION"); region == "" && r != "" {
			region = r
		}
		if r := os.Getenv("AWS_DEFAULT_REGION"); region == "" && r != "" {
			region = r
		}
		// Scope to this specific bucket (path-style and virtual-hosted forms),
		// never the whole s3.amazonaws.com host: any public S3 bucket could
		// otherwise receive image requests from the app.
		bucket := u.Host
		if region != "" {
			return []string{
				"https://s3.amazonaws.com/" + bucket + "/",
				"https://" + bucket + ".s3.amazonaws.com",
				fmt.Sprintf("https://s3.%s.amazonaws.com/%s/", region, bucket),
				fmt.Sprintf("https://%s.s3.%s.amazonaws.com", bucket, region),
			}
		}

		return []string{
			"https://s3.amazonaws.com/" + bucket + "/",
			"https://" + bucket + ".s3.amazonaws.com",
		}
	}

	return nil
}
