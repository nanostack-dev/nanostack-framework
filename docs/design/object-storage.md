# Object storage: design

```mermaid
flowchart LR
  subgraph Before
    S0[Service] -->|file bytes in rows| P0[(PostgreSQL)]
  end
  subgraph After
    S1[Service<br/>nanos3.Bucket] -->|put, get, head, delete, list| O[(One S3 bucket<br/>any provider, or versitygw on a laptop)]
    S1 -->|1. signed address, no key| C[Runner or browser]
    C -->|2. upload or download| O
    S1 -->|3. CheckUpload| O
  end
```

- **Change:** a new released module, `s3`, holds `s3/nanos3` (one bucket behind a small API) and `s3/s3test` (a real local store for tests).
- **Why:** Echopoint must keep the files of browser test runs outside PostgreSQL. A customer's runner uploads them and must never hold a storage key.
- **Decisions:** D1 its own Go module. D2 `aws-sdk-go-v2`. D3 versitygw locally, not a disk implementation. D4 an upload address signs the exact size. D5 the framework buffers one part at a time.
- **Cost:** a fifth module to tag, and an upload holds up to `part_size` × `upload_concurrency` bytes in memory.
- **Added on 2026-12-25:** Alexis chose to keep the files of dev on the server's second disk, and an S3 provider for prod. D6 covers dev.
- **Open:** the provider. Run the contract suite against it before the first production write.

- Date: 2026-12-25. This page is a dated snapshot. The [package guide](../../s3/nanos3/README.md) and the code describe the current behavior.

## D1. `s3` is a nested module

The root module's requirements reach the module graph of every service. `s3` follows `gen`: its own `go.mod`, which requires the root, and tags `s3/vX.Y.Z`. The root never requires `s3`, and `internal/layers` tests that. In the import layers `s3` is an integration, like `pg` and `redis`.

Rejected: a package of the root module, as `redis/nanoredis` is. It is simpler to release, but every service would resolve the AWS modules.

## D2. `aws-sdk-go-v2`

Measured on 2026-12-25 with `service/s3` v1.119.3 and `minio-go` v7.4.1. Both SDKs put, got and presigned against four local servers.

| | `aws-sdk-go-v2` | `minio-go` |
|---|---|---|
| Modules added to `go.mod` | 10, all AWS | 19, from 12 publishers |
| Module graph (`go list -m all`) | 21 | 231 |
| Stripped test binary | 8.2 MB | 7.9 MB |
| Presigned upload that signs type and length | `PresignPutObject` | `PresignHeader`, which its source plans to deprecate |
| Checksums other stores refuse | CRC32 by default; `WhenRequired` turns it off | off by default |
| Maintenance | daily releases by AWS | active; its server project is archived |

The module graph and the presign API decide. The checksum default is the known trap, so the client sets `WhenRequired` for requests and responses. `DeleteObjects` still requires a checksum: the client sends `Content-MD5`, which every S3 store has had to accept, instead of the newer CRC32 header. Every upload body is signed with its SHA-256, so the store still detects a damaged body.

## D3. versitygw as the local store

Measured with one probe of 45 requests: odd keys, conditional writes, multipart, presigned addresses that were changed, replayed or expired, and CORS.

| | versitygw 1.12.0 | RustFS 1.1.0 | SeaweedFS 4.59 | Garage 2.6.0 | MinIO |
|---|---|---|---|---|---|
| License | Apache-2.0 | Apache-2.0 | Apache-2.0 | AGPL-3.0 | AGPL-3.0 |
| State | monthly releases | first stable releases | weekly releases | active | archived, no image on Docker Hub |
| arm64 and amd64 image | yes | yes | yes | yes | no |
| Image download | 37 MB | 261 MB | 289 MB | 11 MB | n/a |
| Memory after the probe | 25 MB | 54 MB | 180 MB | not measured | n/a |
| `If-None-Match` and `If-Match` | enforced | enforced | enforced | **ignored** | n/a |
| Signed size and type | enforced | enforced | enforced | enforced | n/a |
| CORS without a bucket rule | one flag | one variable | default | needs a bucket rule | n/a |
| Known gap | keys `a` and `a/b` cannot both exist | none found | stores `\` as `/` | conditional writes | n/a |

versitygw wins: it enforces everything the API promises, it is small, and it keeps objects as plain files that a developer can open. Its gap is a file system's: a key cannot also be the folder of another key. RustFS is the fallback if that gap ever matters.

Rejected: an implementation on the local disk behind an interface. It would need its own signed addresses, its own HTTP server and its own CORS, and a test that passes on it says nothing about signatures, S3 errors or multipart uploads.

## D4. What an upload address binds

A presigned `PUT` signs the key, the content type, the exact content length and, on request, `If-None-Match: *`. S3 has no maximum size for a presigned `PUT`. A POST policy has one (`content-length-range`), but not every provider supports POST uploads, Cloudflare R2 among them. So the client that wants an address first says how large its file is. `AnySize` leaves the size open. `CheckUpload` reads the stored size and type after the upload.

## D5. One buffered part at a time

`Put` reads the body into parts and gives each request a complete buffer. Each request can then be signed, retried and bounded in time, on http and https. The SDK's transfer manager was rejected: this needs about 100 lines, and the parts keep one size, which Cloudflare R2 requires.

## D6. The dev server runs the same S3 store on its disk

```mermaid
flowchart LR
  B[Browser or runner] -->|api host, any path| P[Proxy of the server]
  P -->|/bucket/...| V[versitygw]
  P -->|the rest| S[Service]
  S -->|S3 API, inside the server| V
  V --> D[(Folder on the second disk)]
```

Two ways to keep files on a server's disk were weighed. (a) An implementation on the disk behind this API, with signed addresses that the service serves itself. (b) The local S3 store of D3 with its data on that disk.

The case for (a) was that it needs no second process and no new host name. The second half is not true of (b): a presigned address is `host/bucket/key`, so a path route on the existing host reaches the store. That was proved with Traefik in front of versitygw: upload, replay, range read, and an unsigned listing, while the other paths still reached the service.

The needs of a real deployment were then tested on (b), and versitygw met them: a restart, a kill in the middle of an upload, 16 writers on two store processes and one folder, a full disk, a non-root owner, and a body that is larger than signed. The [guide](../../s3/nanos3/README.md#run-it-on-a-servers-own-disk) lists the results.

(b) wins. Dev then runs the code, the signatures and the errors that prod runs. (a) is a second store to write and secure: its own signatures, conditional writes across processes, ranges, limits and browser rules. It would also send every video through the service. The cost of (b) is one container of about 25 MB.

Two gaps were closed in the module, for every store: `Expire` deletes by age, because a disk has no lifecycle rules, and a download address needs a file name or a type that runs no script, because dev serves files on the service's own host.

## Failure rules

| Case | Rule |
|---|---|
| Upload fails, or its context is cancelled | The multipart upload is aborted under its own 10-second deadline. |
| Conditional write gets no answer | It is not retried: a second attempt would find the first one's object and report a conflict. |
| Store down at start | The build fails. With `required: false` it logs a warning, and `/readyz` ignores the store. |
| Wrong key, secret or bucket | The build always fails. |
| Bucket missing | `ErrBucketNotFound`, never `ErrNotFound`, so a cleanup does not read it as "already deleted". |
