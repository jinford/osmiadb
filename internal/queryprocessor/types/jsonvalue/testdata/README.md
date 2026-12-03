# Test data of jsonvalue

`JSONTestSuite/` is a copy of the parsing tests of JSONTestSuite.

* Source: <https://github.com/nst/JSONTestSuite>, the directory `test_parsing` at the commit `1ef36fa01286573e846ac449e8683f8833c5b26a` (2024-11-22).
* License: MIT. The license text is in `JSONTestSuite/LICENSE`.
* The files are copied without a change.

The name of each file says what a parser does with it:

* `y_`: a parser accepts it.
* `n_`: a parser refuses it.
* `i_`: the parser decides.

`decisions.txt` decides each `i_` file by the rules of the type `JSON`, and also names the `y_` files that the type `JSON` refuses. The tests of the package and the conformance tests read it.
