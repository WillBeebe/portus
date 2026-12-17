# Try Portus locally

Move one approved file into a local directory, resume from the last byte saved and publish only after the size and SHA-256 digest check out.

- Source: https://github.com/WillBeebe/portus
- Collection: https://catena.fyi (Catena, infrastructure for verifiable multi-agent cooperation)

## Get Portus

Use Git and Go 1.26 or newer on Linux or macOS. Portus uses only the standard library and works offline.

```sh
git clone https://github.com/WillBeebe/portus.git
cd portus
go build -o portus ./cmd/portus
```

## Run the demo

The demo moves a 4 MiB file, stops at 1 MiB and resumes with a fresh reader. It cleans up its temporary files when finished.

```sh
./portus demo
```

## Resume by hand

The first command intentionally stops after one byte and exits 2. The second reads only the remaining two bytes from the source.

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

## Limits

Obtain the digest and size from a trusted approval that is independent of the transferred file. Portus never executes a transferred file.
