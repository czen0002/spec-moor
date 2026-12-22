# Third-party notices

SpecMoor binaries include Go standard-library code plus direct and transitive
dependencies. Distribute this file, the SpecMoor MIT `LICENSE`, and the entire
`licenses/` directory with each binary.

The release's [module inventory](licenses/modules.txt) lists the versions
selected by the union of the five CLI dependency graphs. The upstream license
and notice texts are under `licenses/<module-path>/`, including licenses for
embedded and translated third-party code. The release build uses
`scripts/release-notices.txt` to check the module versions and copy the reviewed
files from their original sources.

Go's license, patent grant, vendored dependency texts, and source notices are
under `licenses/go/`. The build log identifies the Go toolchain.
