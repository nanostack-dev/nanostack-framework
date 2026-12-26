# s3/nanos3

The nano module for object storage: one bucket of any store that speaks the S3 API. The same service code runs in three places and only its settings differ: a laptop and tests, with one small container and no cloud account; a server that keeps the files on its own disk; and a provider such as Cloudflare R2 or AWS S3.

It is in its own Go module, so only a service that stores files resolves the AWS SDK:

```sh
go get github.com/nanostack-dev/nanostack-framework/s3
```

- **Provides:** `*Bucket` from `NewBucket(ctx, Config, *slog.Logger, trace.TracerProvider)`.
- **Lifecycle:** `*Bucket` is a `Stopper` (closes idle connections) and a `HealthChecker` (lists one key, for `/readyz`; a passed check stands for 30 seconds).
- **Start:** `NewBucket` reports every wrong setting at once, then lists one key. A refused key or a missing bucket fails the build and says which setting to check. So does a store that does not answer, unless `required` is false.
- **Tracing:** an operation is a child span (`s3.put`, `s3.get`, ...) only when its context has a span. A span has the bucket and the error code, never a key: a key names a tenant. The module has no metrics, as the other integrations.

The [design](../../docs/design/object-storage.md) gives the reasons for the SDK, the local store and the module layout.

## Use

```go
// The runner never holds the storage key: it gets an address for one file.
// It says how large the file is. Check that number before you sign it.
const maxVideo = 64 << 20
if declaredSize < 1 || declaredSize > maxVideo { ... } // refuse the request
key := "browser-tests/" + org + "/" + run + "/video"
upload, err := bucket.PresignUpload(ctx, key, nanos3.UploadOptions{
	Lifetime: 10 * time.Minute, ContentType: "video/webm", Size: declaredSize, IfAbsent: true,
})
// upload has Method, URL, Headers and ExpiresAt, and JSON tags to send them.

// When the runner says that it is done:
file, err := bucket.CheckUpload(ctx, key, nanos3.UploadLimits{MaxSize: maxVideo, ContentType: "video/webm"})

// After the service checked who asks:
download, err := bucket.PresignDownload(ctx, key, nanos3.DownloadOptions{Lifetime: time.Minute, ContentType: "video/webm"})

// From the service itself:
file, err = bucket.Put(ctx, key, reader, nanos3.PutOptions{Size: size, ContentType: "image/png"})
content, err := bucket.Get(ctx, key) // an io.ReadCloser; GetRange reads a part
if errors.Is(err, nanos3.ErrNotFound) { ... }

// Delete everything of one run. End the prefix with a slash.
var keys []string
for object, err := range bucket.All(ctx, "browser-tests/"+org+"/"+run+"/") { ... keys = append(keys, object.Key) }
err = bucket.DeleteMany(ctx, keys)
```

`Head`, `Delete`, `List` (one page), `Copy` and `Expire` (delete by age) complete the API.

### Errors

Every error is a `*nanos3.Error` (`DeleteMany`: a `*nanos3.DeleteError` with one of them per key). Test the kind with `errors.Is`:

| Kind | Meaning |
|---|---|
| `ErrNotFound` | No object has the key. |
| `ErrPreconditionFailed` | `IfAbsent` found an object, or `IfMatch` found another ETag. |
| `ErrAccessDenied` | The store refused the key, the signature or the permission. |
| `ErrUnavailable` | No answer, or a 5xx or 429, after every attempt. A write may still have happened. |
| `ErrFull` | The disk is full, or a quota is used up. Nothing was stored. |
| `ErrBucketNotFound` | The bucket does not exist. It is never `ErrNotFound`. |
| `ErrInvalidRange` | The object has no byte in the range. An empty object has no range. |
| `ErrSizeMismatch` | The body of `Put` has another size than declared. Nothing was stored. |
| `ErrUploadMismatch` | `CheckUpload` found a larger object or another type. |
| `ErrInvalidArgument` | A wrong key, size or option. Nothing was sent. |
| `ErrRejected` | Another refusal, with the S3 code in the message, or an answer that is not from an S3 store. |

`DeleteMany` stops at the first request that the store does not answer, and reports the keys that it did not send as failed too.

When the caller's context ends, `errors.Is` finds `context.Canceled` or `context.DeadlineExceeded` (with `ErrUnavailable`).

### Keys

A new key is 1 to 1024 bytes of UTF-8, `key_prefix` included. The module refuses what stores read differently: control characters, a backslash, `.` and `..` segments, a slash at the start or the end, and two slashes in a row. Any other character works, such as spaces, unicode, `+`, `%` and `?`.

- Do not put a name that a user or a web page chose in a key. Use an ID, and give the name to `DownloadOptions.Filename`.
- For the local store, keep each segment (the text between two slashes) at 255 bytes or less, and do not use a key as the folder of another one (`run` and `run/video`). Providers accept both; a file system does not.
- `Page.Next` can hold a full key, with `key_prefix` and the keys of others. Do not give it to a client.

### Large objects

A body over `part_size` is uploaded in parts, `upload_concurrency` at a time. One upload holds at most `part_size` × `upload_concurrency` bytes in memory (24 MiB with the defaults), and about twice that while a buffer of an unknown size grows. The service limits how many uploads run at a time. Declare the size when it is known. S3 takes at most 10,000 parts, so an object over 10,000 × `part_size` (78 GiB with the default) gets larger parts, and its upload holds more memory. When an upload fails or its context ends, the module removes the parts. One case remains: a context that ends while the store starts a multipart upload can leave an upload without parts.

A process that is killed in the middle of an upload leaves parts, which the provider bills. Give each bucket of a provider a lifecycle rule that aborts incomplete multipart uploads after a day, and one that deletes old objects. A store on a disk has no such rules: call [`Expire`](#delete-old-files) there.

## Presigned addresses

An address is a credential until it expires. `SignedRequest` hides its query from `fmt` and `slog`; its `URL` field is the real one. Do not log it.

What the signature of an upload address binds, and what it does not:

| | Bound | Note |
|---|---|---|
| Key, method, lifetime | yes | At most 7 days. A transfer that started in time may end later. |
| Content type | yes | The header only. A client can send any bytes under it: S3 never looks at the content. |
| Size | exactly `Size` | S3 has no maximum for a presigned `PUT`. So ask the client for the size first, refuse one that is too large, and sign it. |
| Size with `AnySize: true` | no | The client can send up to the provider's limit (5 GiB in S3). Call `CheckUpload`, and delete what is too large. |
| Other headers | no | A client can add `Content-Encoding`, `Content-Disposition` or `Cache-Control`, and the store keeps them. An address of `PresignDownload` overrides what would make a browser run the file. |
| One use only | with `IfAbsent` | Without it, the address can replace the object until it expires, also after `CheckUpload`. |

A `Size` below 1 is refused: the signature does not cover a length of zero. Store an empty object with `Put`.

The client sends `Method` to `URL` with exactly the `Headers`, and a body of the signed size. A browser and every HTTP library add `Content-Length` themselves:

```js
await fetch(upload.url, { method: upload.method, headers: upload.headers, body: file })
```

A download address needs a `Filename`, which makes a browser save the file, or a `ContentType` that runs no script: an image other than SVG, a video, an audio, plain text or JSON. The signature binds both. Without this rule, an HTML file that a client uploaded would run its scripts on the store's host. Range requests work, so a `<video>` element can seek.

A Go client sets `req.ContentLength` when its body is not a `bytes` or `strings` reader; without it the request is chunked, and the store refuses it.

A browser needs a CORS rule on the bucket. For the addresses of this module it is: your origins, the methods `GET` and `PUT`, and the request headers `content-type` and `if-none-match`. The local store accepts every origin.

## Configuration

Section `storage` gives `STORAGE_*`.

| Setting | Default | Meaning |
|---|---|---|
| `endpoint` | required | URL of the S3 API that the service calls, without the bucket. |
| `public_endpoint` | `endpoint` | URL of the same store for presigned addresses, when a browser or a runner reaches it by another name. |
| `region` | `us-east-1` | Region of the signature. R2 accepts `us-east-1` and `auto`. |
| `bucket` | required | The bucket. The module does not create it. |
| `access_key_id`, `secret_access_key` | required | The storage key. The secret is a `secret.Secret`. |
| `path_style` | `true` | `host/bucket/key`. Turn it off for a store that wants `bucket.host/key`. |
| `key_prefix` | none | Put before every key, such as an environment. Callers never see it. |
| `required` | `true` | When false, a store that does not answer neither fails the start nor `/readyz`. A wrong key or bucket still fails the start. |
| `part_size` | 8 MiB | Bytes of one upload request, from 5 MiB. |
| `upload_concurrency` | 3 | Parts of one object at a time. |
| `request_timeout` | 1m | Limit of one attempt, and of one read of a download that stalls. |
| `max_attempts` | 3 | Attempts when the store is unavailable. The last request of a conditional `Put` is sent once. |

The module reads no `AWS_*` variable and no shared AWS file.

Set `required: false` in a service that can work without its files. Otherwise an outage of the provider takes every instance out of the load balancer.

## Delete old files

A provider deletes old objects with a lifecycle rule. For a store on a disk, the service calls `Expire` from its scheduler, for example once a day. Two replicas may call it at once:

```go
deleted, err := bucket.Expire(ctx, "browser-tests/", time.Now().AddDate(0, 0, -30))
```

It also removes the parts of uploads that never ended.

## Run it locally

The local store is [versitygw](https://github.com/versity/versitygw), an S3 server that keeps objects as plain files. Its image has arm64 and amd64 versions. Each directory of `/data` is a bucket.

```yaml
services:
  storage:
    image: versity/versitygw:v1.12.0
    environment:
      ROOT_ACCESS_KEY: local
      ROOT_SECRET_KEY: local-secret
    entrypoint: ["sh", "-c"]
    command: ["mkdir -p /data/files && exec versitygw --cors-allow-origin '*' --health /health posix /data"]
    ports: ["127.0.0.1:7070:7070"]
    volumes: ["storage:/data"]
    healthcheck:
      test: ["CMD", "wget", "-qO-", "http://127.0.0.1:7070/health"]
      interval: 2s
volumes:
  storage:
```

A service on the host:

```sh
STORAGE_ENDPOINT=http://localhost:7070
STORAGE_BUCKET=files
STORAGE_ACCESS_KEY_ID=local
STORAGE_SECRET_ACCESS_KEY=local-secret
```

A service in the same compose project reaches the store by its service name, and the browser does not. Give both:

```sh
STORAGE_ENDPOINT=http://storage:7070
STORAGE_PUBLIC_ENDPOINT=http://localhost:7070
```

## Run it on a server's own disk

The store is the same container, with a folder of the disk as `/data`. Each of these was checked on 2026-12-25 with versitygw 1.12.0:

| Need | How the store does it |
|---|---|
| Files survive a restart | They are plain files under `/data/<bucket>/<key>`. The content type and the ETag are extended attributes. |
| A write is atomic | It writes an unnamed temporary file and links it when it is complete. After a kill in the middle of an upload, the key has no object. A reader never sees a mix of two versions. |
| Several replicas at once | Every replica of the service calls the one store. Two store containers on one folder also work: of 16 writers with `IfAbsent`, one wins. |
| Full disk | 507, which gives `ErrFull`. The files that exist stay readable. |
| Nothing without a signature | A listing or a read without one gives 403. The store compares signatures in constant time. |
| A key stays in its folder | The module and the store both refuse `..`. |

```yaml
services:
  storage:
    image: versity/versitygw:v1.12.0
    user: "10001:10001"
    environment: # from the secrets of the server
      ROOT_ACCESS_KEY: ${STORAGE_ACCESS_KEY_ID}
      ROOT_SECRET_KEY: ${STORAGE_SECRET_ACCESS_KEY}
    command: ["--cors-allow-origin", "https://app.example.com", "--health", "/health", "posix", "--fsync", "/data"]
    volumes: ["/mnt/files/storage:/data"]
```

What the server must provide:

- **The folder.** The source of the `/data` volume, here `/mnt/files/storage`. Mount the disk first: when it is missing, Docker creates the folder on the system disk.
- **The buckets.** One directory in it per bucket, such as `/mnt/files/storage/files`. Nothing creates it.
- **The owner.** The user of `user:` must own the folder and the buckets: `chown -R 10001:10001 /mnt/files/storage`. Any numeric user works; do not run the store as root.
- **The file system.** It must keep extended attributes, as ext4 and xfs do.
- **Space.** Nothing limits a bucket. Alert on the disk, and call `Expire`.

Browsers and runners reach the store with presigned addresses, so it needs a public address. It does not need a host name of its own. The path of an address starts with the bucket, so a route of an existing host is enough, and the signature stays valid because the proxy changes neither the host nor the path. With Traefik:

```yaml
    labels:
      - traefik.enable=true
      - "traefik.http.routers.files.rule=Host(`api.example.com`) && PathPrefix(`/files/`)"
      - traefik.http.services.files.loadbalancer.server.port=7070
      - traefik.http.routers.files.middlewares=files
      - traefik.http.middlewares.files.headers.contenttypenosniff=true
      - "traefik.http.middlewares.files.headers.contentsecuritypolicy=sandbox; default-src 'none'; img-src 'self'; media-src 'self'"
```

```sh
STORAGE_ENDPOINT=http://storage:7070
STORAGE_PUBLIC_ENDPOINT=https://api.example.com
STORAGE_BUCKET=files
```

- Choose a bucket name that is not the first segment of an API path.
- Do not strip the path prefix and do not rewrite the `Host` header: both are signed.
- A proxy ends a request that takes too long, by default after 60 seconds to read it in Traefik. Raise that limit for large files on slow lines. Check the largest body that a CDN in front of it accepts, too.
- The store's access log has the query of each address. Those signatures work until they expire.

## Tests

`s3/s3test` gives a test a real store. It needs Docker, starts the container on first use and gives each test its own key prefix:

```go
bucket := s3test.Bucket(t)      // *nanos3.Bucket, emptied when the test ends
cfg := s3test.Config(t)         // nanos3.Config, for a whole service
server := s3test.StartServer(t) // a store to Pause, Resume or Stop
```

The contract suite checks what a store must do for this module. It runs on the container by default. Run it on a real provider before the first production write, with a key for a bucket that holds nothing else:

```sh
cd s3
export S3_TEST_ENDPOINT=https://... S3_TEST_BUCKET=... S3_TEST_ACCESS_KEY_ID=... S3_TEST_SECRET_ACCESS_KEY=...
go test -tags integration -count=1 -run TestContract ./nanos3
```

`S3_TEST_REGION` and `S3_TEST_PATH_STYLE` are optional. Each run writes about 100 MB under a random prefix and deletes it.

## Provider differences

Checked with the contract suite on 2026-12-25:

| Store | Result |
|---|---|
| versitygw 1.12.0 | Passes. A key cannot be the folder of another key, and a segment has at most 255 bytes. |
| RustFS 1.1.0 | Passes. |
| SeaweedFS 4.59 | Passes. It stores a backslash in a key as a slash, which is why the module refuses one. |
| Garage 2.6.0 | Fails: it ignores `If-None-Match` and `If-Match`, so `IfAbsent` and `IfMatch` overwrite without an error. |

**Backblaze B2 needs a decision first.** Other S3 clients report that it refuses `If-None-Match` ([Proxmox](https://lists.proxmox.com/pipermail/pbs-devel/2025-July/014234.html)). An upload address with `IfAbsent` would then fail there, and without `IfAbsent` a client can replace its file until the address expires. Cloudflare documents the header for R2 ([conditional operations](https://developers.cloudflare.com/r2/api/s3/conditional-operations/)).

No cloud provider was checked yet. What their documentation and the S3 API say:

- Some stores refuse the CRC32 checksums that newer AWS SDKs send by default. This module sends none: the signature covers the SHA-256 of each upload, and `DeleteMany` sends `Content-MD5`.
- Cloudflare R2 wants every part except the last to have one size. This module does that.
- `Head` of a missing object in a missing bucket is `ErrNotFound`: S3 answers a `HEAD` without a body.
- AWS S3 answers 403, not 404, for a missing key when the storage key may not list the bucket. The start check needs that permission anyway.
