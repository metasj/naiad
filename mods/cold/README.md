# Cold packs (`cold`)

Sharded, read-only solid-block zstd+dictionary pack storage (`NPK1`) for billion-entry (`Ga`) wikis on Naiad, with transparent **Copy-on-Write (Materialize-on-Edit)** promotion into live SQLite.

## Usage

```sh
# Build sharded .npk packs from a JSONL/.jsonl.gz stream or Markdown directory
./naiad cold build -in entries.jsonl.gz -out ./packs -shards 64

# Serve a live Naiad wiki backed by local packs or an HTTP Range-capable object bucket (R2 / S3 / HF)
./naiad -db hot.db -cold ./packs serve
./naiad -db hot.db -cold https://bucket.example.org/newpedia-v0/ -cold-cache 64 serve
```

## Semantics
- **Hot SQLite always wins:** edited pages and moderator deletions in SQLite shadow cold entries without touching immutable `.npk` shards.
- **Copy-on-Write:** opening `?edit` or sending `PUT /w/TITLE` with `If-Match: "0"` materializes revision 1 in live SQLite.
- **Blue links across 1B entries:** `Module.Exist` resolves links against the 2-level sorted shard index without decompressing blocks.
- **Low RAM:** Only the 64-byte header, optional zstd dictionary, and coarse 8-byte key index (~32 KB per 1M-entry shard = ~32 MB for 1,024 shards / 1B entries) stay resident.
