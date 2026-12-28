# v0.6.9 (2026-12-17)

* **Dependency Update**: Bump minimum Go version to 1.25.
* **Dependency Update**: Update to smithy-go v1.31.2.
* **Dependency Update**: Updated to the latest SDK module versions

# v0.6.8 (2026-12-15)

* **Dependency Update**: Update to smithy-go v1.31.0.
* **Dependency Update**: Updated to the latest SDK module versions

# v0.6.7 (2026-12-14)

* **Dependency Update**: Update to smithy-go v1.30.0.
* **Dependency Update**: Update to smithy-go v1.30.1.
* **Dependency Update**: Updated to the latest SDK module versions

# v0.6.6 (2026-12-10)

* **Dependency Update**: Updated to the latest SDK module versions

# v0.6.5 (2026-12-09)

* **Dependency Update**: Updated to the latest SDK module versions

# v0.6.4 (2026-12-08)

* **Dependency Update**: Update to smithy-go v1.29.0.
* **Dependency Update**: Updated to the latest SDK module versions

# v0.6.3 (2026-12-07)

* **Dependency Update**: Updated to the latest SDK module versions

# v0.6.2 (2026-12-02)

* **Dependency Update**: Updated to the latest SDK module versions

# v0.6.1 (2026-12-01.2)

* **Dependency Update**: Updated to the latest SDK module versions

# v0.6.0 (2026-12-01)

* **Feature**: Add DownloadFile API. DownloadFile accepts a filepath and owns the underlying file descriptor, allowing the transfermanager to perform platform-specific optimizations around writing to disk.
* **Feature**: Add NewFromConfig constructor, which constructs a transfermanager-owned S3 client and underlying HTTP transport by default. Use of this new constructor is preferred for high-throughput operations, though additional tuning may still be required.
* **Feature**: Improve CPU usage of DownloadObject calls by buffering disk writes.
* **Bug Fix**: Revert the change that let `GetObject` and `DownloadObject` accept a short response for any chunk of a ranged download, which could return a successful download with missing bytes.
* **Dependency Update**: Updated to the latest SDK module versions

# v0.5.15 (2026-11-29)

* **Dependency Update**: Updated to the latest SDK module versions

# v0.5.14 (2026-11-27)

* **Dependency Update**: Update smithy-go to v1.28.11
* **Dependency Update**: Updated to the latest SDK module versions

# v0.5.13 (2026-11-25)

* **Dependency Update**: Update to smithy-go v1.28.10.
* **Dependency Update**: Updated to the latest SDK module versions

# v0.5.12 (2026-11-24)

* **Bug Fix**: Fix GetObject and DownloadObject failing or reporting an incorrect length when the requested byte range extends past the end of an S3 object.
* **Bug Fix**: Preserve the abort error alongside the original upload error when an S3 multipart upload and its cleanup both fail.
* **Bug Fix**: Quick exit GetObject body read for empty buffer so it does not cause deadlock
* **Bug Fix**: Retry part body read failures in `GetObject` up to `PartBodyMaxRetries`, matching `DownloadObject`.

# v0.5.11 (2026-11-19)

* **Dependency Update**: Updated to the latest SDK module versions

# v0.5.10 (2026-11-18)

* **Dependency Update**: Updated to the latest SDK module versions

# v0.5.9 (2026-11-17)

* **Dependency Update**: Updated to the latest SDK module versions

# v0.5.8 (2026-11-16)

* **Dependency Update**: Updated to the latest SDK module versions

# v0.5.7 (2026-11-10)

* **Dependency Update**: Update to smithy-go v1.28.9.
* **Dependency Update**: Updated to the latest SDK module versions

# v0.5.6 (2026-11-09)

* **Dependency Update**: Updated to the latest SDK module versions

# v0.5.5 (2026-11-06)

* **Dependency Update**: Updated to the latest SDK module versions

# v0.5.4 (2026-11-05)

* **Dependency Update**: Updated to the latest SDK module versions

# v0.5.3 (2026-11-04)

* **Dependency Update**: Update to smithy-go v1.28.8.
* **Dependency Update**: Updated to the latest SDK module versions

# v0.5.2 (2026-10-30)

* **Dependency Update**: Updated to the latest SDK module versions

# v0.5.1 (2026-10-27)

* **Dependency Update**: Update to smithy-go v1.28.7.
* **Dependency Update**: Updated to the latest SDK module versions

# v0.5.0 (2026-10-26)

* **Feature**: Improve DownloadDirectory throughput and memory usage by downloading objects with DownloadObject, and only replace an existing file once its download succeeds.
* **Dependency Update**: Updated to the latest SDK module versions

# v0.4.19 (2026-10-22)

* **Bug Fix**: Update smithy-go to v1.28.6
* **Dependency Update**: Updated to the latest SDK module versions

# v0.4.18 (2026-10-21)

* **Dependency Update**: Updated to the latest SDK module versions

# v0.4.17 (2026-10-19)

* **Bug Fix**: Fix the concurrent reader panic when buffer len is smaller than capacity

# v0.4.16 (2026-10-09.2)

* **Dependency Update**: Update to smithy-go v1.28.5.
* **Dependency Update**: Updated to the latest SDK module versions

# v0.4.15 (2026-10-08)

* **Dependency Update**: Update to smithy-go v1.28.4.
* **Dependency Update**: Updated to the latest SDK module versions

# v0.4.14 (2026-10-06)

* **Dependency Update**: Updated to the latest SDK module versions

# v0.4.13 (2026-10-01)

* No change notes available for this release.

# v0.4.12 (2026-09-30)

* **Dependency Update**: Updated to the latest SDK module versions

# v0.4.11 (2026-09-28)

* **Bug Fix**: Add reassembly check for GetObject parts mode so mismatch between response part range and calculated position will throw error

# v0.4.10 (2026-09-24)

* **Dependency Update**: Updated to the latest SDK module versions

# v0.4.9 (2026-09-23)

* **Dependency Update**: Updated to the latest SDK module versions

# v0.4.8 (2026-09-21)

* **Dependency Update**: Updated to the latest SDK module versions

# v0.4.7 (2026-09-14)

* **Dependency Update**: Updated to the latest SDK module versions

# v0.4.6 (2026-09-11)

* **Dependency Update**: Updated to the latest SDK module versions

# v0.4.5 (2026-09-09)

* **Bug Fix**: Fix potential deadlock in GetObject calls.
* **Dependency Update**: Updated to the latest SDK module versions

# v0.4.4 (2026-09-08)

* **Dependency Update**: Updated to the latest SDK module versions

# v0.4.3 (2026-09-04)

* **Dependency Update**: Updated to the latest SDK module versions

# v0.4.2 (2026-08-31.2)

* **Dependency Update**: Updated to the latest SDK module versions

# v0.4.1 (2026-08-28)

* **Bug Fix**: Fix DownloadObject bug so parts can be read to correct offset regardless of parts sizes change
* **Bug Fix**: Fix GetObject bug so object parts can be read to correct offset regardless of parts sizes change
* **Dependency Update**: Updated to the latest SDK module versions

# v0.4.0 (2026-08-27)

* **Feature**: Support connection read timeouts in the SDK. This is currently available on an opt-in basis by setting env `AWS_ENABLE_DEFAULT_SOCKET_TIMEOUT_2026=true`.
* **Dependency Update**: Updated to the latest SDK module versions

# v0.3.17 (2026-08-26)

* **Dependency Update**: Update to smithy-go v1.28.0.
* **Dependency Update**: Updated to the latest SDK module versions

# v0.3.16 (2026-08-25)

* **Dependency Update**: Update to smithy-go v1.27.10.
* **Dependency Update**: Updated to the latest SDK module versions

# v0.3.15 (2026-08-20)

* **Dependency Update**: Updated to the latest SDK module versions

# v0.3.14 (2026-08-18)

* **Bug Fix**: Close each file transferred during directory upload/download to avoid leaking file handles

# v0.3.13 (2026-08-14)

* **Dependency Update**: Update to smithy-go v1.27.8.
* **Dependency Update**: Updated to the latest SDK module versions

# v0.3.12 (2026-08-10)

* **Dependency Update**: Update to smithy-go v1.27.7.
* **Dependency Update**: Updated to the latest SDK module versions

# v0.3.11 (2026-08-06)

* **Dependency Update**: Updated to the latest SDK module versions

# v0.3.10 (2026-08-05)

* **Dependency Update**: Updated to the latest SDK module versions

# v0.3.9 (2026-08-03)

* **Dependency Update**: Updated to the latest SDK module versions

# v0.3.8 (2026-07-31.2)

* **Dependency Update**: Updated to the latest SDK module versions
* **Dependency Update**: Upgrade to smithy-go v1.27.6 to fix various serde issues in HTTP binding services.

# v0.3.7 (2026-07-29)

* **Dependency Update**: Updated to the latest SDK module versions

# v0.3.6 (2026-07-28)

* **Bug Fix**: Fix flaky test from feature/s3/transfermanager upload retry
* **Bug Fix**: Forward SSE-C, VersionId, RequestPayer and other fields to HeadObject call when using transfer manager
* **Dependency Update**: Update to smithy-go v1.27.5.
* **Dependency Update**: Updated to the latest SDK module versions

# v0.3.5 (2026-07-21)

* **Dependency Update**: Updated to the latest SDK module versions

# v0.3.4 (2026-07-17)

* No change notes available for this release.

# v0.3.3 (2026-07-16)

* **Dependency Update**: Updated to the latest SDK module versions

# v0.3.2 (2026-07-13)

* **Dependency Update**: Updated to the latest SDK module versions

# v0.3.1 (2026-07-08.2)

* **Dependency Update**: Updated to the latest SDK module versions

# v0.3.0 (2026-07-08)

* **Feature**: Add RequestChecksumCalculation config.

# v0.2.14 (2026-07-06)

* **Dependency Update**: Updated to the latest SDK module versions

# v0.2.13 (2026-07-01)

* **Bug Fix**: Bump smithy-go to 1.27.3, fix JSON encorder for document.Number, endpoint host label format validation and CBOR union serialization on new serde
* **Bug Fix**: Fix Transfer Manager error logic to preserve the first error found
* **Dependency Update**: Updated to the latest SDK module versions

# v0.2.12 (2026-06-29)

* **Dependency Update**: Updated to the latest SDK module versions

# v0.2.11 (2026-06-16)

* **Dependency Update**: Updated to the latest SDK module versions

# v0.2.10 (2026-06-10)

* **Dependency Update**: Updated to the latest SDK module versions

# v0.2.9 (2026-06-08)

* **Dependency Update**: Updated to the latest SDK module versions

# v0.2.8 (2026-06-05.2)

* **Bug Fix**: Fix the concurrent reader to return cached read error instead of panic when called again

# v0.2.7 (2026-06-05)

* **Bug Fix**: Fix upload object flaky test to avoid repeat closing test ctx channel

# v0.2.6 (2026-06-04)

* **Dependency Update**: Update to smithy-go v1.27.1 to fix several union-related deserialization bugs in schema-serde-enabled services.
* **Dependency Update**: Updated to the latest SDK module versions

# v0.2.5 (2026-06-03)

* **Dependency Update**: Updated to the latest SDK module versions

# v0.2.4 (2026-06-02)

* **Dependency Update**: Updated to the latest SDK module versions

# v0.2.3 (2026-06-01)

* No change notes available for this release.

# v0.2.2 (2026-05-29)

* **Dependency Update**: Update to smithy-go v1.26.0.
* **Dependency Update**: Updated to the latest SDK module versions

# v0.2.1 (2026-05-28)

* **Bug Fix**: Feature parity for transfer manager v2 to allow range download, support checksum type config, fix error from failed transfer's follow-up due to ctx cancellation, honor mpu threshold and add back max upload parts option
* **Dependency Update**: Updated to the latest SDK module versions

# v0.2.0 (2026-05-27)

* **Feature**: Add SHA-512 support for s3 operations
* **Dependency Update**: Updated to the latest SDK module versions

# v0.1.22 (2026-05-22)

* **Dependency Update**: Updated to the latest SDK module versions

# v0.1.21 (2026-05-06)

* **Dependency Update**: Updated to the latest SDK module versions

# v0.1.20 (2026-04-30)

* **Bug Fix**: Reinstate Location output field on Upload operations.

# v0.1.19 (2026-04-29)

* **Dependency Update**: Update to smithy-go v1.25.1.
* **Dependency Update**: Updated to the latest SDK module versions

# v0.1.18 (2026-04-22)

* **Dependency Update**: Updated to the latest SDK module versions

# v0.1.17 (2026-04-17)

* **Dependency Update**: Bump smithy-go to 1.25.0 to support endpointBdd trait
* **Dependency Update**: Updated to the latest SDK module versions

# v0.1.16 (2026-04-16)

* **Dependency Update**: Updated to the latest SDK module versions

# v0.1.15 (2026-04-07)

* **Dependency Update**: Updated to the latest SDK module versions

# v0.1.14 (2026-04-02)

* **Dependency Update**: Updated to the latest SDK module versions

# v0.1.13 (2026-03-31)

* **Dependency Update**: Updated to the latest SDK module versions

# v0.1.12 (2026-03-26)

* **Dependency Update**: Updated to the latest SDK module versions

# v0.1.11 (2026-03-23)

* **Dependency Update**: Updated to the latest SDK module versions

# v0.1.10 (2026-03-13)

* **Bug Fix**: Replace usages of the old ioutil/ package throughout the SDK.
* **Dependency Update**: Updated to the latest SDK module versions

# v0.1.9 (2026-03-12)

* **Dependency Update**: Updated to the latest SDK module versions

# v0.1.8 (2026-03-05)

* **Dependency Update**: Updated to the latest SDK module versions

# v0.1.7 (2026-03-03)

* **Bug Fix**: Modernize non codegen files with go fix
* **Dependency Update**: Bump minimum Go version to 1.24
* **Dependency Update**: Updated to the latest SDK module versions

# v0.1.6 (2026-02-26)

* **Dependency Update**: Updated to the latest SDK module versions

# v0.1.5 (2026-02-23)

* **Dependency Update**: Updated to the latest SDK module versions

# v0.1.4 (2026-02-18)

* **Dependency Update**: Updated to the latest SDK module versions

# v0.1.3 (2026-02-17)

* **Dependency Update**: Updated to the latest SDK module versions

# v0.1.2 (2026-01-30)

* **Bug Fix**: Don't enforce the default part size as a minimum.

# v0.1.1 (2026-01-28)

* **Dependency Update**: Updated to the latest SDK module versions

