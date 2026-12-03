# Test vectors of the text form of FLOAT64

The text form of FLOAT64 is the text that ECMAScript and RFC 8785 write for a
number. These files hold the published tests of that text.

## rfc8785-samples.txt

The samples of RFC 8785, Appendix B, "Number Serialization Samples":
https://www.rfc-editor.org/rfc/rfc8785#appendix-B

Each line has the bits of an IEEE 754 double in hexadecimal, a space, and
the text of the number. A line without a text is a value that JSON does not
have: NaN or an infinity.

Copyright (c) 2020 IETF Trust and the persons identified as the document
authors. All rights reserved. The samples are copied from the RFC under the
IETF Trust Legal Provisions: https://trustee.ietf.org/license-info

## es6-static.txt and es6-sha256.txt

The ES6 number test set of the reference implementation of RFC 8785:
https://github.com/cyberphone/json-canonicalization/tree/master/testdata

The test set is a sequence of doubles that a program generates, with the
text of each double. Each line of the set is the bits of the double in
hexadecimal, a comma, the text, and a newline. The sequence starts with the
doubles of es6-static.txt. Then come the 2000 doubles whose bits are
0x0010000000000000 and the next 1999 integers. Then come doubles from a chain
of SHA-256 hashes: the first block is the SHA-256 hash of 32 zero bytes, and
each next block is the SHA-256 hash of the block before it. Each block gives
four doubles, from its bytes in little-endian order, without the zeros, the
NaNs, and the infinities.

es6-static.txt has the doubles that the program `testdata/numgen.go` of the
repository lists first, one in hexadecimal on each line. es6-sha256.txt has
the SHA-256 hash of the first lines of the set, and the number of these
lines, from `testdata/README.md` of the repository.

Copyright 2006-2021 WebPKI.org (http://webpki.org). The doubles of
es6-static.txt are copied from `testdata/numgen.go`, which is licensed under
the Apache License, Version 2.0: https://www.apache.org/licenses/LICENSE-2.0
