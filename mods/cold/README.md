# Cold packs (`cold`)

Sharded, read-only solid-block zstd+dictionary pack storage (`NPK2`, backward-compatible with `NPK1`) for billion-entry (`Ga`) wikis on Naiad, with transparent **Copy-on-Write (Materialize-on-Edit)** promotion into live SQLite.

## Usage

```sh
# Build sharded .npk packs from a JSONL/.jsonl.gz stream or Markdown directory
./naiad cold build -in entries.jsonl.gz -out ./packs -shards 64 -block 128 -level better

# Merge independent collections with different shard counts via prefix routing
./naiad cold merge -out ./packs -name newpedia-v0 Place/=./packs/geonames Book/=./packs/openlibrary

# Serve a live Naiad wiki backed by local packs or an HTTP Range-capable object bucket (R2 / S3 / HF)
./naiad -db hot.db -cold ./packs serve
./naiad -db hot.db -cold https://bucket.example.org/newpedia-v0/ -cold-cache 64 serve
```

## Semantics
- **Hot SQLite always wins:** edited pages and moderator deletions in SQLite shadow cold entries without touching immutable `.npk` shards.
- **Copy-on-Write:** opening `?edit` or sending `PUT /w/TITLE` with `If-Match: "0"` materializes revision 1 in live SQLite.
- **Space & bandwidth economy (`NPK2`):** 12-byte index records (-25% index size), default 128-entry solid zstd blocks, configurable `-level fast|default|better|best`, disk-streamed block assembly during build, `If-None-Match: "0"` → `304 Not Modified` on `?raw`, and `Cache-Control` headers on immutable anonymous cold responses.
- **Blue links across 1B entries:** `Module.Exist` resolves links against the 2-level sorted shard index without decompressing blocks.
- **Low RAM:** Only the 64-byte header, optional zstd dictionary, and coarse 8-byte key index (~24 KB per 1M-entry shard = ~24 MB for 1,024 shards / 1B entries) stay resident.

