<p align="center">
  <img src="site/logo.svg" width="72" height="72" alt="Portus" />
</p>

<h1 align="center">Portus</h1>

<p align="center">
  <strong>Resume the delivery. Publish only the approved bytes.</strong><br />
  Move one approved file into a local directory, resume from the last byte saved and publish only after the size and SHA-256 digest check out.
</p>

<p align="center">
  <a href="site/agents.md">Agent Brief</a> ·
  <a href="#try-a-transfer">Try a Transfer</a> ·
  <a href="#use-from-go">Use from Go</a> ·
  <a href="#recovery-and-limits">Recovery and Limits</a> ·
  <a href="https://catena.fyi">Catena</a>
</p>

Portus moves one approved file into a local directory. A broken connection can
resume from the last byte saved. The finished file appears at the destination
only after Portus has checked its exact size and SHA-256 digest.

Portus is a Tier 1 tool. This Go module uses the standard library on Linux and macOS. It
works offline with ordinary files. A caller can supply a range reader for a
separate transport. The caller authenticates the approval and decides which
file may be read and where the result belongs.

## Try a transfer

With Go 1.26 or later, build the command and run a 4 MiB example. The demo
stops at 1 MiB and resumes with a fresh reader. It cleans up its temporary
files when finished.

```sh
go build -o portus ./cmd/portus
./portus demo
```

Try a real transfer with a known three-byte fixture. The first command that
receives the file intentionally stops after one byte. The second reads only
the remaining two bytes from the source.

```sh
dir=$(mktemp -d)
printf abc > "$dir/source"
digest=ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad
./portus receive --source "$dir/source" --dest "$dir/output" \
  --size 3 --sha256 "$digest" --max-bytes 1 || test "$?" -eq 2
./portus receive --source "$dir/source" --dest "$dir/output" \
  --size 3 --sha256 "$digest"
cmp "$dir/source" "$dir/output"
```

For an actual exchange, obtain the digest and size from a trusted approval
independent of the transferred file. Choose the destination locally in a
private, existing directory. A digest supplied by the sender alone cannot
establish authorization.

Each transfer emits one `agent-report/v1` JSON object on standard output.
Local diagnostics go to standard error. The report includes the byte count
reused from earlier runs in `result.resumed_bytes`, bytes newly saved in
`result.written_bytes`, and the digest after successful publication.

| Exit | Status | Meaning |
| --- | --- | --- |
| 0 | `ok` | The file matched the approval and was published. The demo removes its copy. |
| 2 | `attention` | The requested byte limit was reached. Repeat without the limit to finish. |
| 1 | `error` | Inspect the diagnostic before retrying. |

## Use from Go

```go
result, err := portus.Transfer(ctx, source, localPath, portus.Approval{
    SHA256: approvedDigest,
    Size: approvedSize,
}, portus.Options{})
```

`source` implements `io.ReaderAt`. Portus reads within the approved range in
blocks up to 256 KiB. It checks exact source length when the reader provides
`Stat` or `Size`. A generic reader may expose a bounded part of a larger file.
The caller must restrict source access and handle transport authentication,
encryption, timeouts and revocation. Context cancellation takes effect between
reads. To pause deliberately, set `Options.MaxBytes` to a positive byte budget
and check `errors.Is(err, portus.ErrInterrupted)`.

## Recovery and limits

- A private `.portus-*.part` file records progress for one destination, digest
  and size. Use the same three values to resume. Treat partial data as
  unverified. Only the final pass reads the full staged file locally.
- A digest mismatch discards the damaged partial. Other failures can leave
  a partial for the next run. Remove abandoned partials only after stopping
  their transfers. Portus reserves names beginning with `.portus-`.
- Use an owner-controlled local directory with advisory locks and hard links.
  Portus refuses destination symlinks and existing files, locks the partial
  against competing transfers, and publishes by creating a hard link. If
  cleanup fails after linking, the verified destination may already exist.
- Anyone controlling the receiving machine can inspect or alter local files.
  The digest verifies the approved bytes. It cannot establish that their
  contents are safe to execute. Portus never executes a transferred file.

Run `go test -race ./...` and `go vet ./...` for the local checks. The tests
cover interruption, bounded reads, corrupted partials, link handling and
concurrent attempts to publish the same destination.

## Infrastructure for cooperation

The [five-project exercise](https://github.com/WillBeebe/casus#run-the-five-project-exercise) combines two Tier 1 tools (Testis and Portus) with three experiments (Tessera, Forma and Casus). Each project can run separately. The [ecosystem roadmap](https://github.com/WillBeebe/nexum/blob/main/docs/ECOSYSTEM_ROADMAP.md) describes the wider effort.

## Website

The static site for Portus lives in [site/](site/) and has no dependencies. Check it with `python3 site/build.py --check`, or run `python3 site/build.py` and serve `site/dist`. To deploy, set the Vercel root directory to `site`.
