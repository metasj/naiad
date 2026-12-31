# uploads

Takes large files in pieces at `/s/uploads`, checks their hash and keeps them under it in the folder of files. `images` and `video` need it.

`-upload-max`, `-upload-daily` and `-upload-min-free` set its limits. `naiad gc-files -dry-run` lists stored files that no page uses any more; without `-dry-run` it deletes them.
