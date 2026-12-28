---
weight: 606
toc: true
title: Release
menu:
    docs:
        parent: community
lead: ""
images: []
draft: false
---

# Release schedule

Following [Prometheus](https://github.com/prometheus/prometheus/blob/main/RELEASE.md) and [Thanos](https://github.com/thanos-io/thanos/blob/main/docs/release-process.md), this project aims for a predictable release schedule.

The release cycle for cutting releases is every 6 weeks

| Release | Date of release (year-month-day) | Release shepherd                         |
|---------|----------------------------------|------------------------------------------|
| v0.107  | 2028-03-20                       | **searching for volunteer**              |
| v0.106  | 2028-02-07                       | **searching for volunteer**              |
| v0.105  | 2027-12-27                       | **searching for volunteer**              |
| v0.104  | 2027-11-15                       | **searching for volunteer**              |
| v0.103  | 2027-10-04                       | **searching for volunteer**              |
| v0.102  | 2027-08-23                       | **searching for volunteer**              |
| v0.101  | 2027-07-12                       | **searching for volunteer**              |
| v0.100  | 2027-05-31                       | **searching for volunteer**              |
| v0.99   | 2027-04-19                       | **searching for volunteer**              |
| v0.98   | 2027-03-08                       | Jayapriya Pai (Github: @slashpai)        |
| v0.97   | 2027-01-25                       | Simon Pasquier (GitHub: @simonpasquier)  |
| v0.96   | 2026-12-14                       | Jayapriya Pai (Github: @slashpai)        |
| v0.95   | 2026-10-14                       | Simon Pasquier (GitHub: @simonpasquier)  |
| v0.94   | 2026-09-02                       | Jayapriya Pai (Github: @slashpai)        |
| v0.93   | 2026-07-22                       | Simon Pasquier (GitHub: @simonpasquier)  |
| v0.92   | 2026-06-10                       | Jayapriya Pai (Github: @slashpai)        |
| v0.91   | 2026-04-29                       | Simon Pasquier (GitHub: @simonpasquier)  |
| v0.90   | 2026-03-18                       | Jayapriya Pai (Github: @slashpai)        |
| v0.89   | 2026-02-04                       | Simon Pasquier (GitHub: @simonpasquier)  |
| v0.88   | 2025-12-24                       | Jayapriya Pai (Github: @slashpai)        |
| v0.87   | 2025-11-12                       | Simon Pasquier (GitHub: @simonpasquier)  |
| v0.86   | 2025-10-01                       | Jayapriya Pai (Github: @slashpai)        |
| v0.85   | 2025-08-20                       | Simon Pasquier (GitHub: @simonpasquier)  |
| v0.84   | 2025-07-09                       | M Viswanath Sai (Github: @mviswanathsai) |
| v0.83   | 2025-05-28                       | M Viswanath Sai (Github: @mviswanathsai) |
| v0.82   | 2025-04-16                       | Jayapriya Pai (Github: @slashpai)        |
| v0.81   | 2025-03-05                       | Simon Pasquier (GitHub: @simonpasquier)  |
| v0.80   | 2025-01-22                       | Jayapriya Pai (Github: @slashpai)        |

If any of the maintainers is interested in volunteering please create a pull request against the [prometheus-operator/prometheus-operator](https://github.com/prometheus-operator/prometheus-operator) repository and propose yourself for the release series of your choice.

## Release shepherd responsibilities

The release shepherd is responsible for the entire release series of a major or minor release, including all patch releases. Some preparations should be done a few days in advance.

* We aim to keep the main branch in a working state at all times. In principle, it should be possible to cut a release from main at any time. In practice, things might not work out as nicely. A few days before the release is scheduled, the shepherd should check the state of main. Following their best judgement, the shepherd should try to expedite features/bug fixes that are still in progress but should make it into the release. On the other hand, the shepherd may hold back merging last-minute invasive and risky changes that are better suited for the next major release.
* On the date listed in the table above, the release shepherd cuts the release and creates a new branch called `release-<major>.<minor>` starting at the commit tagged for the release.
* If regressions or critical bugs are detected, they need to get fixed before cutting a new release.

See the next section for details on cutting an individual release.

## AI-assisted release PR preparation

An AI agent skill is available at `.agents/skills/release-prep/SKILL.md` to
guide an AI agent (e.g. Cursor, Claude) through the release preparation steps
(dependency bumps, version bumps, code generation and CHANGELOG updates). The
skill includes review gates to ensure human approval at each step.

To use it, invoke the skill with:

```text
/release-prep prepare the release for vX.Y.Z
```

## How to cut a new release

> This guide is strongly based on the [Prometheus release instructions](https://github.com/prometheus/prometheus/blob/main/RELEASE.md).

## Branch management and versioning strategy

We use [Semantic Versioning](http://semver.org/).

We maintain a separate branch for each minor release, named `release-<major>.<minor>`, e.g. `release-1.1`, `release-2.0`.

The usual flow is to merge new features and changes into the `main` branch and to merge bug fixes into the latest release branch. Bug fixes are then merged into `main` from the latest release branch. The `main` branch should always contain all commits from the latest release branch.

If a bug fix got accidentally merged into `main`, cherry-pick commits have to be created in the latest release branch, which then have to be merged back into `main`. Try to avoid that situation.

Maintaining the release branches for older minor releases happens on a best effort basis.

## Update Go dependencies

A couple of days before the release, consider submitting a PR against the `main` branch to update the Go dependencies.

```bash
make update-go-deps
make tidy
```

## Update operand versions

A couple of days before the release, update the [default versions](https://github.com/prometheus-operator/prometheus-operator/blob/f6ce472ecd6064fb6769e306b55b149dfb6af903/pkg/operator/defaults.go#L20-L31) of Prometheus, Alertmanager and Thanos if newer versions are available.

## Prepare your release

For a new major or minor release, work from the `main` branch. For a patch release, work in the branch of the minor release you want to patch (e.g. `release-0.43` if you're releasing `v0.43.2`).

Bump the version in the `VERSION` file in the root of the repository.

A number of files have to be re-generated, this is automated with the following make target:

```bash
make clean generate
```

Bump the version of the `pkg/apis/monitoring` and `pkg/client` packages in `go.mod`:

```bash
go mod edit -require "github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring@v$(< VERSION)" pkg/client/go.mod
go mod edit -require "github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring@v$(< VERSION)"
go mod edit -require "github.com/prometheus-operator/prometheus-operator/pkg/client@v$(< VERSION)"
```

Now that all version information has been updated, an entry for the new version can be added to the `CHANGELOG.md` file.

Note that CHANGELOG.md should only document changes relevant to users of prometheus-operator, including external API changes, performance improvements, and new features. Do not document changes of internal interfaces, code refactoring and clean-ups, doc changes and changes to the build process, etc.

Entries in the `CHANGELOG.md` are meant to be in this order:

* `[CHANGE]`
* `[FEATURE]`
* `[ENHANCEMENT]`
* `[BUGFIX]`

Create a PR for the changes to be reviewed.

You can use the GitHub UI to see the difference between the release branch and the latest stable release.

For example: https://github.com/prometheus-operator/prometheus-operator/compare/v0.72.0...release-0.73

Unless exception, the latest tag shouldn't contain commits that don't exist in the release branch.

## Publish the new release

For new minor and major releases, create the `release-<major>.<minor>` branch starting at the PR merge commit.
Push the branch to the remote repository with

**Note:** The remote name `origin` is assumed to be pointed to `github.com/prometheus-operator/prometheus-operator`. If you have a different remote name, use that instead of `origin`. Verify this using `git remote -v`.

```bash
git push origin release-<major>.<minor>
```

You could also create the release branch directly from Github UI as well if the current main branch HEAD is what release branch should be based on.

From now on, all work happens on the `release-<major>.<minor>` branch.

Tag the new release with a tag named `v<major>.<minor>.<patch>`, e.g. `v2.1.3`. Note the `v` prefix. Tag also the `github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring` module with `pkg/apis/monitoring/v<major>.<minor>.<patch>` and the `github.com/prometheus-operator/prometheus-operator/pkg/client` module with `pkg/client/v<major>.<minor>.<patch>`. You can do the tagging on the commandline:

```bash
tag="v$(< VERSION)"
git tag -s "${tag}" -m "${tag}"
git tag -s "pkg/apis/monitoring/${tag}" -m "pkg/apis/monitoring/${tag}"
git tag -s "pkg/client/${tag}" -m "pkg/client/${tag}"
git push origin "${tag}" "pkg/apis/monitoring/${tag}" "pkg/client/${tag}"
```

Signed tag with a GPG key is appreciated, but in case you can't add a GPG key to your Github account using the following [procedure](https://docs.github.com/articles/generating-a-gpg-key), you can replace the `-s` flag by `-a` flag of the `git tag` command to only annotate the tag without signing.

Once a tag is created, the `publish` Github action will push the container images to [quay.io](https://quay.io/organization/prometheus-operator) and [ghcr.io](https://github.com/prometheus-operator/prometheus-operator/pkgs/container/prometheus-operator). Wait until the [publish](https://github.com/prometheus-operator/prometheus-operator/actions/workflows/publish.yaml) workflow is complete before going to the next step.

We have observed in the past that if we create a draft release and publish it later assets are not attached correctly hence its advised to wait till all workflow jobs (at least the publish job) are completed to create the release.

Go to https://github.com/prometheus-operator/prometheus-operator/releases/new, associate the new release with the before pushed tag, paste in changes made to `CHANGELOG.md` and click "Publish release".

Once release is published, the [release workflow](https://github.com/prometheus-operator/prometheus-operator/actions/workflows/release.yaml) uploads assets to the newly created release. The [update website workflow](https://github.com/prometheus-operator/prometheus-operator/actions/workflows/update-website.yaml) opens a pull request to publish that version on the website.

For patch releases, submit a pull request to merge back the release branch into the `main` branch.

## Update website

Review and merge the website pull request opened by the [update website](https://github.com/prometheus-operator/prometheus-operator/actions/workflows/update-website.yaml) workflow. If it did not run, trigger it manually with the release version.

Take a breath. You're done releasing.
