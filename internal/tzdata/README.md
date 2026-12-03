# The embedded time zone data

The binary embeds the IANA Time Zone Database, so that it never reads the zone files of the operating system.

* `zoneinfo.zip` holds the compiled zones, as Go builds them with `lib/time/update.bash`. That script compiles the release with `PACKRATDATA=backzone PACKRATLIST=zone.tab`.
* `version.txt` holds the version of the IANA release, such as `2026c`.
* `tzdatatest/testdata/tzdata.tar.gz` is the source of the same release. The tests compile it a second time, with `tzdatatest`, and compare every zone and link with `zoneinfo.zip`.

## How to replace the data

Replace the data only for a release of the DB, and name the new version in the release notes.

1. Find a Go release whose `lib/time/update.bash` sets `DATA` to the new version. Copy its `lib/time/zoneinfo.zip` to `zoneinfo.zip`.
   You can also run `update.bash` of that Go release on your machine. It downloads the release and builds the same file.
2. Write the version in `version.txt`.
3. Download `tzdata<version>.tar.gz` and `tzdata<version>.tar.gz.asc` from <https://data.iana.org/time-zones/releases/>.
   Check the signature with `gpg --verify tzdata<version>.tar.gz.asc tzdata<version>.tar.gz`.
   The key of the releases has the fingerprint `7E37 92A9 D8AC F7D6 33BC 1588 ED97 E90E 62AA 7E34`.
4. Copy the tarball to `tzdatatest/testdata/tzdata.tar.gz`, and update `tzdatatest/testdata/README.md`.
5. Run `go test ./internal/tzdata/... ./internal/queryprocessor/types/timeval/`.
   The tests fail when the version, a name, or an offset of `zoneinfo.zip` differs from the source.
