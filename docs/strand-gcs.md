# Strand on Google Cloud Storage

`internal/strand/gcs` is a [`storage.Store`](strand-storage.md) for a bucket. It
also copies retained revisions to an independent store and reports which objects
nothing needs. It can only read and create objects. It has no delete or overwrite.

**Status.** Tested against an in-memory bucket with generated files. It has never
contacted Google, and no CLI command or server uses it yet. See
[what still needs real infrastructure](#what-still-needs-real-infrastructure).

## Using it

```go
auth := gcs.Bearer{Token: token} // func(context.Context) (string, error)
primary, err := gcs.New(cache, "gs://example-bucket/team", auth)
pin, err := gcs.Publish(ctx, primary, dir, manifest, "ada")
revisions = append(revisions, gcs.Revision{Manifest: pin})
```

- **Location.** Set it in local operator settings, never from a manifest's
  `stores`. Objects go to `team/sha256/<hex>`. Give each Beads project its own
  prefix, because a report covers one prefix and one list of revisions.
- **Credentials.** The package never looks for any. `Bearer` calls your `Token`
  function for each request, so that function should cache and refresh. It sends
  tokens only to `https://storage.googleapis.com`, and redirects aren't followed.
  You can pass any other authenticated `http.RoundTripper` instead.
- **Deadlines.** Pass a context with one. There is no other timeout.

`Has` downloads and hashes the object every time, even with a warm cache. `Get`
uses the verified cache first, so warm reads work offline.

`Put` saves to the cache, checks the bucket, uploads if the object is missing, then
downloads it again to check the digest. Uploads use `ifGenerationMatch=0`, which
succeeds only for an unused name, and carry a CRC32C for the service to check. If
another writer wins or the reply is lost, `Put` succeeds only if the live bytes match.

| Result | Meaning |
| --- | --- |
| `false, nil` from `Has`, or `fs.ErrNotExist` | Missing, confirmed by a listing. A missing bucket or token file is never reported this way |
| `storage.ErrIntegrity` | The object has the wrong bytes. It is left alone, and needs an operator |
| `*gcs.Error` | The request failed. `Status` is the HTTP code, or zero without a response. `Cause` may hold private details, so it isn't printed |

Nothing is retried automatically. Every call is safe to repeat, with a fresh reader
for `Put`. Back off first after 429 or 5xx.

## Revisions

`Publish` uploads a bundle's files, then its [manifest](strand-artifacts.md) as one
more object. The manifest's pointer is the revision. `Resolve` checks that a store
holds the manifest and every file in it, without trusting a cache.

When a newer revision replaces one, set `Superseded` and keep it in the list.
**The list of revisions is the only root.** Without it every object looks orphaned
and a backup can't be read by name. Nothing saves the list yet. Store it with the
Beads project and include it in that project's backup.

## Backup and restore

```go
err = gcs.Copy(ctx, primary, backup, revisions)   // back up
err = gcs.Copy(ctx, backup, recovered, revisions) // restore
_, err = gcs.Resolve(ctx, recovered, revision.Manifest)
```

Either side can be any `storage.Store`, including a local directory.

- Each object is checked in the source itself, so a warm cache can't hide a loss.
- A manifest is copied last, and only if all its files arrived.
- A lost object fails the revisions that use it. The others still copy, and the
  error names what failed. An outage stops the copy.
- Objects already in the destination are verified there and not read from the source.
  A successful backup therefore doesn't prove the primary is intact.

Keep the backup in another Google Cloud project, with different administrators and
a retention policy on the bucket. To rehearse, restore to an empty store using only
the backup and the saved list, then run `Resolve` on every revision.

## Retention and the dry run

```go
policy := gcs.Policy{History: 0, Grace: 30 * 24 * time.Hour}
report, err := primary.Report(ctx, revisions, policy, readAt)
fmt.Print(report) // totals only. The Report value has every object.
```

| Class | In | Kept |
| --- | --- | --- |
| Published | A current revision | Always |
| Historical | A superseded revision | Forever, or for `History` if it is set |
| Expired | Only revisions past `History` | Until older than `Grace` |
| Orphaned | No revision | Until older than `Grace` |

An object shared by several revisions gets the strongest class. `Grace` counts from
the upload and must be at least a day. It covers uploads whose revision isn't
recorded yet. 30 days is a reasonable start.

`readAt` is when you read the list, before calling `Report`. The report flags
candidates and never acts on them. It lists none at all if a retained revision has
a lost object, and it rejects an empty list. It can't detect an incomplete list.
Sizes come from the listing, so use `Resolve` to check the bytes. Run a report on
the backup too: `Lost` there means a gap in the backup.

### Before anything deletes

Collection isn't implemented. A collector would need to:

1. Hold a lock that stops publishing. `Put` accepts an object that already exists,
   so a publisher could reuse an orphan just as it is deleted.
2. Read the list and run the report under that lock, and require no losses in the
   primary or the backup.
3. Delete only candidates, with the reported `Generation` and `Metageneration` as
   preconditions, using a credential that publishers don't have.
4. Run the report again, and undelete if anything is now lost.

Never apply the primary's report to the backup.

## Bucket settings

These are recommendations. Nothing checks them.

- Publishers need `storage.objects.create`, `get` and `list`. Withhold `delete`,
  which is also what overwriting needs. Restores need only `get` and `list`.
- Turn on uniform access, public access prevention and soft delete.
- Don't add lifecycle rules that delete by age. A published object can be years old.

## What still needs real infrastructure

- Every Cloud Storage behaviour above is simulated: create preconditions, CRC
  rejection, 404s, listing, paging and permissions. Run the same steps against a
  disposable bucket first.
- A real token source, such as workload identity or the metadata server.
- Bucket settings, backup isolation, soft delete, undelete and a retention policy.
- Throughput, cost and quotas. Every `Has` and `Put` downloads the object, and a
  restore downloads each one twice.
- Large files. An upload is a single request, so an interrupted one starts over.

## Checks

```sh
GOPROXY=off go test -mod=readonly -race ./internal/strand/gcs
go test -v -run 'TestIsolatedRestore|TestDryRunReport' ./internal/strand/gcs
```

No sockets or credentials are used. The second command restores from a backup with
the primary and all caches gone, and prints a dry-run report.
