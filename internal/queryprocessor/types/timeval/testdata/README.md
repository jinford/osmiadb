# Test vectors

`rfc3339.txt` holds the examples of section 5.8 of RFC 3339, "Date and Time on the Internet: Timestamps": <https://www.rfc-editor.org/rfc/rfc3339#section-5.8>.

* The first column of each line is an example, copied as the RFC writes it.
* The second column is what the DB reads from the example. The RFC describes each example in words; the second column writes that meaning in the form of the DB. The DB does not accept a leap second, so the two examples of a leap second are errors.
* License: RFC 3339 is Copyright (C) The Internet Society (2002). Its Full Copyright Statement allows copies of the document and of parts of it.
