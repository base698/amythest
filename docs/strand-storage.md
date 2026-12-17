# Strand object storage

`internal/strand/storage` implements `Store` for a local directory and for
SFTP with a local cache. Both accept a validated [artifact pointer](strand-artifacts.md).
The only object key is `sha256/<64 lowercase hex digits>`. Paths, authors,
asset names and remote URLs never enter the key or an SFTP command. Different
names for the same bytes share one object.

## Using a store

```go
cache, err := storage.NewLocal(cacheDir)
if err != nil {
    return err
}
remote, err := storage.NewSFTP(cache, operatorConfig, nil)
if err != nil {
    return err
}
if err := remote.Put(ctx, pin, src); err != nil {
    return err
}
r, err := remote.Get(ctx, pin)
if err != nil {
    return err
}
defer r.Close()
_, err = io.Copy(dst, r)
return err
```

Use `cache` directly for a local-only store. Pass a context with a deadline
for remote work. The caller owns the source reader and closes the reader
returned by `Get`.

| Operation | Local | SFTP |
| --- | --- | --- |
| `Has(ctx, pin)` | Verify the stored size and SHA-256. | Download and verify the remote object, even with a warm cache. Discard the probe copy. |
| `Get(ctx, pin)` | Hash the open file, rewind it and return that descriptor. | Try the verified cache first. Fetch a missing or corrupt entry into a temporary file and verify before replacing it. |
| `Put(ctx, pin, src)` | Check the supplied bytes even for duplicate pins. Publish by same-directory rename. | Save locally, verify any existing remote copy, then upload only if missing. |

A confirmed miss returns `false, nil` from `Has` and wraps `fs.ErrNotExist`
from `Get`. A size or digest mismatch wraps `storage.ErrIntegrity`. A valid
local write can repair a corrupt cache entry. A corrupt remote object fails
verification and blocks upload to that key. The adapter never repins data.

Warm reads work offline. Use `cache.Has` for local availability and
`remote.Has` to check publication. If an upload fails, verified bytes can
remain in the cache. Retry `Put` with a fresh reader, for example one from
`cache.Get`. There is no background sync or automatic failover.

If the local cache directory disappears, reopen the adapter with a fresh
cache before retrying. An unavailable cache cannot establish whether remote
bytes are missing. A corrupt cached copy during an outage also leaves remote
integrity unknown. Recovery reports both cases as errors and keeps the
revision available for another attempt.

## Trust and configuration

Keep the cache private with trusted, stable parent directories. The base,
`sha256` directory and object files must be free of symlinks. New directories
use mode `0700` and temporary files use `0600`. Writers publish by rename.
External in-place edits after verification can change what a reader sees.

Supply `SFTPConfig` from trusted machine-local settings. Use a dedicated,
non-administrative Synology SFTP account and a separate key for this share.
Restrict the account on the server to the intended directory, including
listing, reading, creating, renaming and removing its temporary files.
Keep the tree free of symlinks. Server-side access controls enforce confinement.

| Setting | Meaning |
| --- | --- |
| `Host`, `Port` | Explicit hostname or IPv4 address. Zero uses the default SSH port. |
| `Root` | Existing absolute path in the SFTP share namespace, such as `/Strand/objects`. The adapter can create `sha256` below it. Physical paths such as `/volume1/Strand` are rejected. |
| `User` | Dedicated login. Blank, `root` and `admin` are refused. |
| `IdentityFile`, `KnownHostsFile` | Separate absolute paths to a batch-usable private key and an independently verified host-key file. |

Paths must be clean, slash-separated and limited to ASCII letters, digits,
underscores, dots and hyphens in each component. Leave login details, key
paths and secrets out of manifests. An optional manifest store URL such as
`sftp://store.invalid/Strand/objects` is metadata only. Resolve it through
trusted local settings. The adapter never connects based on manifest data.

A nil runner uses the OpenSSH `sftp` executable on PATH in batch mode with
public-key authentication, the configured identity, no agent, no inherited SSH
configuration and strict host-key checking. A supplied `Runner` receives
the cache object directory, client arguments and batch text. Keep these
private and support concurrent calls. The adapter omits client diagnostics
from returned errors.

## Publication and failure handling

The adapter uploads to a unique `.upload-*` sibling, downloads those bytes
and checks the pin before issuing a single `rename`. The server must support
atomic same-directory rename. Concurrent writers may transfer duplicate
bytes. On a rename conflict or lost reply, the adapter accepts success only
after verifying the final object. It never deletes the destination. Cleanup
of a failed upload is best effort. A crash or outage can strand temporary
files, which are never read as objects. Atomic visibility does not guarantee
durability across power loss.

OpenSSH batch exit codes alone cannot establish absence. After a failed
download the adapter checks a directory listing and retries once if the
object appeared. Listing can be expensive for large stores. Allow local disk
space for temporary downloads, including a full read-back during upload.
The OS client finishes receiving a file before Go checks its length.

## Isolated checks

```sh
GOPROXY=off go test -mod=readonly -race ./internal/strand/storage ./internal/strand/artifact
```

Synthetic fixtures cover duplicate and concurrent writes, interrupted
transfers, lost rename replies, offline reads, corrupt data and invalid
configuration. Where available, `TestOpenSSHLocalPipe` uses `sftp -D` and
a local `sftp-server` over pipes with temporary directories. It skips if
the tools or a suitable temporary path are unavailable. These checks use
no network or credentials. Synology authentication, share permissions,
server rename guarantees and real network failures remain untested.
