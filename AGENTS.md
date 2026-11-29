# Guidelines for agents

## Documents

* `docs/README.md` is the map of all documents. Start there.
* The documents in `docs/` are the specification.
* Parts of `docs/design/architecture.ja.md` are marked as reference. They are not normative.

## Rules for the specification

* Write each fact in one place only. In other places, link to it. Do not copy it.
* Make decisions that agree with the design principles. `docs/README.md` links to them. If a decision does not agree with a principle, write the reason next to the decision.
* If the code and the specification do not agree, report it. Do not change the code or the specification to make them agree without approval.
* If you find a contradiction or a gap in the specification, report it. Do not fix it without approval.
* A change to the specification needs approval from a maintainer.

## Language

* Write the documents in `docs/` in the language that `docs/README.md` states.
* Write all other files in English, except Japanese versions. A Japanese version has `.ja` before the file extension, such as `README.ja.md`. Also write commit messages, issues, and pull requests in English.
* When a file has both an English version and a Japanese version, change both in the same change. Translate sentence by sentence, so that each Japanese sentence matches one English sentence.
* Use simple English. Write short sentences. Put one statement in each sentence. Use the same term for the same thing every time.
