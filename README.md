# kario-ci

Scratch test runs of [kario](https://github.com/kario-os/kario). Each branch
`run/<agent>-<n>` is one kario work tree with the commands of its `cirun.json`,
run by its `.github/workflows/run.yml`; a branch goes when its run ends.
Each branch `pre/<name>` is a kario tree about to be published, on which
kario's own `.github/workflows/ci.yml` runs before it goes to kario's main.
This branch holds `.github/workflows/apt-cache.yml`, which caches the .deb
files of the runs' apt packages for them to restore, and a stand-in
`.github/workflows/ci.yml` (GitHub dispatches a workflow only when a file of
its name is on the default branch). Nothing here is a release.
