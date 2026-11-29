# Contributing

English | [日本語](CONTRIBUTING.ja.md)

This file gives the rules for GitHub milestones and issues. The rules for the specification and the code are in [AGENTS.md](AGENTS.md).

In this file, "milestone" means a milestone of the [roadmap](docs/roadmap.ja.md). "GitHub milestone" means the GitHub feature.

## GitHub milestones

### Role

* A GitHub milestone only groups issues and pull requests.
* The roadmap defines the scope, the order, and the completion conditions of each milestone. Do not write them in a GitHub milestone.
* `go run ./tools/milestone <n>` decides whether milestone `<n>` is complete. The progress bar of a GitHub milestone does not decide it.

### Creating

* Create one GitHub milestone for each milestone.
* Create it when the milestone starts. Do not create the GitHub milestone of a later milestone.
* Name it `Milestone <n>: <name>`. `<name>` is the English translation of the name in the roadmap.
* In the description, put only a link to the section of the milestone in the roadmap.
* Do not set a due date.

### Closing

* Close a GitHub milestone after `go run ./tools/milestone <n>` passes on `main`.
* Do not close it while it has open issues. Resolve each open issue, or make it a deferred issue.
* Do not open a closed GitHub milestone again. When a completion condition of a closed milestone stops passing, create a regression issue.

## Issues

There are four kinds of issues.

| Kind | Use | GitHub milestone or label |
| --- | --- | --- |
| Build | Planned work in the current milestone | The current milestone |
| Problem | A problem that you find during work | The current milestone, or the milestone of the broken condition |
| Deferred | Work that belongs to a later milestone | The `deferred` label |
| Feedback | A question or feedback on the design | None |

### All issues

* Close each issue by one fact that anyone can check. Write that fact in one sentence in the issue. This sentence is the closing condition.
* Do not copy text from the specification. Link to it.
* Track each fact in one issue only. If two issues track the same fact, close one of them and link to the other.
* Give each build, problem, and deferred issue either one GitHub milestone or the `deferred` label. Do not give it both.

### Build issues

* The unit of a build issue is one section that the "作るもの" list of the milestone links to. It can also be one part of that section.
* Make it small enough to close with one to a few pull requests. If it is larger, split the section into parts.
* Give it the GitHub milestone of the current milestone.

### Problem issues

Create one problem issue for each problem that you find during work.

| Kind of problem | GitHub milestone |
| --- | --- |
| A contradiction or a gap in the specification | The current milestone |
| Code that does not agree with the specification | The current milestone |
| A regression: a completion condition of an earlier milestone stops passing | The milestone of that condition |

* For a contradiction, a gap, or a disagreement, only report it in the issue. Do not change the code or the specification until a maintainer approves the change.
* If the approved change belongs to a later milestone, make the issue a deferred issue.
* Fix a regression before other work in the current milestone. The completion conditions of earlier milestones must keep passing.

### Deferred issues

* When you find work that belongs to a later milestone, create a deferred issue. Give it the `deferred` label. Do not give it a GitHub milestone.
* In the issue, write the precondition of the work. The precondition is a link to the section of the specification that must be built first.
* Do not write a milestone number in the issue. The number can change, and the precondition does not.
* If you cannot name the precondition, create a problem issue for a gap in the specification instead.

### Feedback issues

* Anyone can create a feedback issue.
* A maintainer turns a feedback issue into a build, problem, or deferred issue, or closes it.

### At the start of a milestone

* Review every open deferred issue.
* If the precondition of a deferred issue is in the scope of the current milestone, take the issue into the milestone. Remove the `deferred` label, and give it the GitHub milestone.
* Leave the other deferred issues as they are.
* Before you close the GitHub milestone of [Milestone 28](docs/roadmap.ja.md#milestone-28全体の検証), close or take in every deferred issue. No deferred issue is open after that.

### What is not an issue

* A milestone itself. The GitHub milestone is enough.
* Each item of the rule ledger or of a list. The [coverage check](docs/roadmap.ja.md#網羅の検査) tracks them.
* Work that starts and ends in one pull request. The description of the pull request is enough.
