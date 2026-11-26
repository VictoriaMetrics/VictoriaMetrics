package objectstorage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsmiddleware "github.com/aws/aws-sdk-go-v2/aws/middleware"
	"github.com/aws/aws-sdk-go-v2/aws/retry"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/feature/s3/manager"
	"github.com/aws/aws-sdk-go-v2/feature/s3/transfermanager"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	smithymiddleware "github.com/aws/smithy-go/middleware"
	smithyhttp "github.com/aws/smithy-go/transport/http"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/fs/fscore"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/logger"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/netutil"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/promauth"
)

// s3Client provides simplified S3 API wrapper around AWS SDK.
type s3Client struct {
	client         *s3.Client
	manager        *transfermanager.Client
	bucket         string
	customEndpoint bool
}

func newS3Client(ctx context.Context, bucket string, opts S3Options) (*s3Client, error) {
	// Options taken from the s3remote package.
	configOpts := []func(*config.LoadOptions) error{
		config.WithDefaultRegion("us-east-1"),
		config.WithRequestChecksumCalculation(aws.RequestChecksumCalculationWhenRequired),
		config.WithResponseChecksumValidation(aws.ResponseChecksumValidationWhenRequired),
		config.WithRetryer(func() aws.Retryer {
			return retry.NewStandard(func(o *retry.StandardOptions) {
				o.Backoff = retry.NewExponentialJitterBackoff(5 * time.Second)
				o.MaxAttempts = 3
				o.Retryables = append(retry.DefaultRetryables, retry.RetryableErrorCode{
					Codes: map[string]struct{}{
						"IncompleteBody": {},
						// Tolerate token expiration as it might be handled by token rotation automatically
						// when using EKS Pod Identity or similar.
						// See: https://github.com/VictoriaMetrics/VictoriaMetrics/issues/9280
						"ExpiredToken": {},
						// S3-compatible stores may return TooManyRequests instead of TooManyRequestsException.
						// See: https://github.com/VictoriaMetrics/VictoriaMetrics/issues/11218
						"TooManyRequests": {},
					},
				}, retry.RetryableHTTPStatusCode{
					Codes: map[int]struct{}{
						// S3-compatible stores may return HTTP 429 for rate limiting instead of HTTP 503.
						429: {},
					},
				}, retry.IsErrorRetryableFunc(func(err error) aws.Ternary {
					if errors.Is(err, io.ErrUnexpectedEOF) {
						return aws.TrueTernary
					}
					return aws.UnknownTernary
				}))
			})
		}),
	}
	if opts.AccessKeyFile != "" || opts.SecretKeyFile != "" {
		p := &fileCredentialsProvider{
			accessKeyFile: opts.AccessKeyFile,
			secretKeyFile: opts.SecretKeyFile,
		}
		configOpts = append(configOpts, config.WithCredentialsProvider(aws.NewCredentialsCache(p)))
	}
	awsCfg, err := config.LoadDefaultConfig(ctx, configOpts...)
	if err != nil {
		return nil, fmt.Errorf("cannot load S3 config: %w", err)
	}

	hc := awshttp.NewBuildableClient()
	if bc, ok := awsCfg.HTTPClient.(*awshttp.BuildableClient); ok {
		hc = bc
	}

	tlsCfg, err := promauth.NewTLSConfig("", "", opts.TLSCAFile, "", opts.TLSInsecureSkipVerify)
	if err != nil {
		return nil, fmt.Errorf("cannot initialize TLS config for S3: %w", err)
	}
	awsCfg.HTTPClient = hc.WithTransportOptions(func(t *http.Transport) {
		t.MaxIdleConnsPerHost = 100
		t.IdleConnTimeout = 90 * time.Second
		t.ResponseHeaderTimeout = 20 * time.Second
		t.TLSClientConfig = tlsCfg
		t.DialContext = netutil.NewStatDialFunc("vm_objectstorage_s3")
	})

	if opts.Endpoint != "" {
		if _, err := url.Parse(opts.Endpoint); err != nil {
			return nil, fmt.Errorf("cannot parse S3 endpoint %q: %w", opts.Endpoint, err)
		}
	}
	s3Opts := func(o *s3.Options) {
		if opts.Endpoint != "" {
			o.BaseEndpoint = new(opts.Endpoint)
			// S3-compatible storages such as MinIO, RustFS and Ceph usually require path-style requests
			// and reject some headers sent by the AWS SDK.
			o.UsePathStyle = opts.ForcePathStyle
			o.APIOptions = append(o.APIOptions, stripSDKTrackingHeaders)
		}
		o.DisableLogOutputChecksumValidationSkipped = true
	}
	client := s3.NewFromConfig(awsCfg, s3Opts)

	if opts.Endpoint == "" {
		region, err := manager.GetBucketRegion(ctx, client, bucket)
		if err != nil {
			return nil, fmt.Errorf("cannot detect the region of bucket %q: %w", bucket, err)
		}
		client = s3.NewFromConfig(awsCfg, s3Opts, func(o *s3.Options) {
			o.Region = region
		})
	}

	tm := transfermanager.New(client, func(o *transfermanager.Options) {
		o.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
	})
	return &s3Client{
		client:         client,
		manager:        tm,
		bucket:         bucket,
		customEndpoint: opts.Endpoint != "",
	}, nil
}

// stripSDKTrackingHeaders removes SDK-specific headers, which some S3-compatible servers reject.
func stripSDKTrackingHeaders(stack *smithymiddleware.Stack) error {
	_, _ = stack.Build.Remove((*awsmiddleware.ClientRequestID)(nil).ID())
	_, _ = stack.Finalize.Remove((*retry.MetricsHeader)(nil).ID())
	_, _ = stack.Finalize.Remove("DisableAcceptEncodingGzip")
	return nil
}

// withContentMD5Checksum replaces SDK checksums with Content-MD5
// for S3-compatible servers that require it in DeleteObjects.
func withContentMD5Checksum(o *s3.Options) {
	o.APIOptions = append(o.APIOptions, func(stack *smithymiddleware.Stack) error {
		_, _ = stack.Initialize.Remove("AWSChecksum:SetupInputContext")
		_, _ = stack.Build.Remove("AWSChecksum:RequestMetricsTracking")
		_, _ = stack.Finalize.Remove("AWSChecksum:ComputeInputPayloadChecksum")
		_, _ = stack.Finalize.Remove("addInputChecksumTrailer")
		return smithyhttp.AddContentChecksumMiddleware(stack)
	})
}

// uploadObject uploads r to key.
//
// See https://docs.aws.amazon.com/AmazonS3/latest/API/API_CreateMultipartUpload.html
func (c *s3Client) uploadObject(ctx context.Context, key string, r io.ReadSeeker) error {
	req := &transfermanager.UploadObjectInput{
		Bucket: new(c.bucket),
		Key:    new(key),
		// r must be seekable, since S3 needs the file size for uploading big files.
		Body: r,
	}
	opts := []func(*transfermanager.Options){
		func(o *transfermanager.Options) {
			// Make the internal per-object worker pool limit explicit.
			// transfermanager spawns up to this many goroutines per single object upload.
			o.Concurrency = manager.DefaultUploadConcurrency
		},
	}
	_, err := c.manager.UploadObject(ctx, req, opts...)
	if err != nil {
		return fmt.Errorf("cannot upload object %q: %w", key, err)
	}
	return nil
}

// getObject returns the contents of the object at key.
//
// See https://docs.aws.amazon.com/AmazonS3/latest/API/API_GetObject.html
func (c *s3Client) getObject(ctx context.Context, key string) ([]byte, error) {
	out, err := c.client.GetObject(ctx, &s3.GetObjectInput{
		Bucket: new(c.bucket),
		Key:    new(key),
	})
	if err != nil {
		return nil, fmt.Errorf("cannot get object %q: %w", key, err)
	}
	defer out.Body.Close()

	data, err := io.ReadAll(out.Body)
	if err != nil {
		return nil, fmt.Errorf("cannot read object %q: %w", key, err)
	}
	return data, nil
}

// getObjectRange reads up to len(buf) bytes of the object at key starting at offset
// and returns the number of bytes read.
//
// It reads fewer bytes without an error if the object ends earlier.
// It returns an error if offset is at or beyond the object end.
//
// See https://docs.aws.amazon.com/AmazonS3/latest/API/API_GetObject.html
func (c *s3Client) getObjectRange(ctx context.Context, key string, buf []byte, offset int64) (int, error) {
	if len(buf) == 0 {
		return 0, nil
	}
	out, err := c.client.GetObject(ctx, &s3.GetObjectInput{
		Bucket: new(c.bucket),
		Key:    new(key),
		Range:  new(fmt.Sprintf("bytes=%d-%d", offset, offset+int64(len(buf))-1)),
	})
	if err != nil {
		return 0, fmt.Errorf("cannot get object part %q: %w", key, err)
	}
	defer out.Body.Close()

	if offset > 0 && out.ContentRange == nil {
		logger.Panicf("FATAL: S3 server ignored the Range header for %q; the S3 implementation isn't supported", key)
	}
	if out.ContentLength == nil {
		logger.Panicf("FATAL: S3 server did not return a Content-Length header for %q", key)
	}

	want := *out.ContentLength
	if want > int64(len(buf)) {
		logger.Panicf("FATAL: S3 server returned %d bytes for %q; want at most %d bytes", want, key, len(buf))
	}

	n, err := io.ReadFull(out.Body, buf[:want])
	if err != nil {
		return 0, fmt.Errorf("cannot read object part %q: %w", key, err)
	}
	return n, nil
}

// deleteObjects deletes up to maxDeleteObjects keys in one request.
// It returns an error if any key wasn't deleted.
//
// See https://docs.aws.amazon.com/AmazonS3/latest/API/API_DeleteObjects.html
func (c *s3Client) deleteObjects(ctx context.Context, keys []string) error {
	if len(keys) == 0 {
		// The server rejects requests without keys.
		return nil
	}
	objects := make([]types.ObjectIdentifier, len(keys))
	for i, k := range keys {
		objects[i] = types.ObjectIdentifier{Key: new(k)}
	}
	var optFns []func(*s3.Options)
	if c.customEndpoint {
		optFns = append(optFns, withContentMD5Checksum)
	}
	out, err := c.client.DeleteObjects(ctx, &s3.DeleteObjectsInput{
		Bucket: new(c.bucket),
		Delete: &types.Delete{
			Objects: objects,
			// Disable verbose response.
			Quiet: new(true),
		},
	}, optFns...)
	if err != nil {
		return fmt.Errorf("cannot delete objects %q: %w", keys, err)
	}
	if len(out.Errors) == 0 {
		return nil
	}
	counts := make(map[string]int)
	for _, e := range out.Errors {
		code := "unknown"
		if e.Code != nil && *e.Code != "" {
			code = *e.Code
		}
		counts[code]++
	}
	codes := make([]string, 0, len(counts))
	for code := range counts {
		codes = append(codes, code)
	}
	sort.Strings(codes)
	msgs := make([]string, 0, len(codes))
	for _, code := range codes {
		msgs = append(msgs, fmt.Sprintf("%s - %d", code, counts[code]))
	}
	msg := strings.Join(msgs, ", ")
	return fmt.Errorf("data was partially removed, encountered errors: %s", msg)
}

// headObject returns true if the object at key exists.
//
// See https://docs.aws.amazon.com/AmazonS3/latest/API/API_HeadObject.html
func (c *s3Client) headObject(ctx context.Context, key string) (bool, error) {
	_, err := c.client.HeadObject(ctx, &s3.HeadObjectInput{
		Bucket: new(c.bucket),
		Key:    new(key),
	})
	if err != nil {
		var nf *types.NotFound
		if errors.As(err, &nf) {
			return false, nil
		}
		return false, fmt.Errorf("cannot head object %q: %w", key, err)
	}
	return true, nil
}

// listObjects returns sizes of the objects with the given key prefix.
//
// See https://docs.aws.amazon.com/AmazonS3/latest/API/API_ListObjectsV2.html
func (c *s3Client) listObjects(ctx context.Context, prefix string) (map[string]int64, error) {
	p := s3.NewListObjectsV2Paginator(c.client, &s3.ListObjectsV2Input{
		Bucket: aws.String(c.bucket),
		Prefix: aws.String(prefix),
	})
	objects := make(map[string]int64)
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("cannot list objects in bucket %q: %w", c.bucket, err)
		}
		for _, o := range page.Contents {
			if o.Key == nil {
				continue
			}
			objects[*o.Key] = aws.ToInt64(o.Size)
		}
	}
	return objects, nil
}

// listCommonPrefixes returns the "directories" located under the given key prefix.
// The prefix must end with "/". Every returned item has the form <prefix><dir>/.
//
// See https://docs.aws.amazon.com/AmazonS3/latest/API/API_ListObjectsV2.html
func (c *s3Client) listCommonPrefixes(ctx context.Context, prefix string) ([]string, error) {
	p := s3.NewListObjectsV2Paginator(c.client, &s3.ListObjectsV2Input{
		Bucket:    aws.String(c.bucket),
		Prefix:    aws.String(prefix),
		Delimiter: aws.String("/"),
	})
	var objects []string
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("cannot list object prefixes in bucket %q: %w", c.bucket, err)
		}
		for _, cp := range page.CommonPrefixes {
			if cp.Prefix == nil {
				continue
			}
			objects = append(objects, *cp.Prefix)
		}
	}
	return objects, nil
}

// fileCredentialsProvider implements aws.CredentialsProvider.
type fileCredentialsProvider struct {
	accessKeyFile string
	secretKeyFile string
}

func (p *fileCredentialsProvider) Retrieve(_ context.Context) (aws.Credentials, error) {
	accessKey, err := fscore.ReadPasswordFromFileOrHTTP(p.accessKeyFile)
	if err != nil {
		return aws.Credentials{}, fmt.Errorf("cannot read access key: %w", err)
	}
	secretKey, err := fscore.ReadPasswordFromFileOrHTTP(p.secretKeyFile)
	if err != nil {
		return aws.Credentials{}, fmt.Errorf("cannot read secret key: %w", err)
	}
	return aws.Credentials{
		AccessKeyID:     accessKey,
		SecretAccessKey: secretKey,
		Source:          "-offload.s3.accessKeyFile",
		CanExpire:       true,
		Expires:         time.Now().Add(time.Minute),
	}, nil
}
