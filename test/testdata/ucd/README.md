# The Unicode Character Database

The tests check the functions of SQL that use Unicode data against these files of the Unicode Character Database. The files are of the version that the package `unicode` of Go carries (`unicode.Version`), because the binary uses the tables of that package.

* `UnicodeData.txt` holds the characters and their simple case mappings.
  * Source: <https://www.unicode.org/Public/17.0.0/ucd/UnicodeData.txt>
  * SHA-256: `2e1efc1dcb59c575eedf5ccae60f95229f706ee6d031835247d843c11d96470c`
* `ReadMe.txt` names the version of the files.
  * Source: <https://www.unicode.org/Public/17.0.0/ucd/ReadMe.txt>
  * SHA-256: `9fe1a90bd32659d7953616283dc2bffaa165518aae9ace026040c42c559ba606`
* License: the Unicode License V3, in `LICENSE.txt`, from <https://www.unicode.org/license.txt>.

## How to replace the files

The version of Go decides the version of the Unicode data. When a new version of Go carries a new version of Unicode, replace the files with those of the same version.

1. Download `UnicodeData.txt` and `ReadMe.txt` from `https://www.unicode.org/Public/<version>/ucd/`.
2. Update the sources and the checksums above.
3. Run `go test ./test/conformance/ -run Unicode`.
   The test fails when the version in `ReadMe.txt` is not `unicode.Version`, or a case mapping differs.
