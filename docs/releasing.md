# Releasing Dragoon

## Preview locally

Run `./scripts/package.sh v0.1.0` from the repository root. The script cross-compiles all four Go binaries, creates archives and SHA-256 checksums in `dist/`, and tests the native archive with temporary history. Pass `darwin` or `linux` as a second argument to package a single platform.

The version comes from the argument. A preview creates no Git tag or GitHub release. The macOS binaries have no Apple Developer ID signature or notarization.

## Publish

1. Write `docs/releases/v0.1.0.md` for the target version. Use a stable tag of the form `vMAJOR.MINOR.PATCH` and match the filename to the tag.
2. Merge the code, release notes and installation examples into `main`. Check that the intended commit passed both CI jobs. Branch and pull request builds exercise packaging with `v0.0.0` and publish nothing.
3. From a clean checkout of that commit, create and push the annotated tag. **Pushing the tag triggers publication.**

   ```sh
   git tag -a v0.1.0 -m "Dragoon v0.1.0"
   git push origin refs/tags/v0.1.0
   ```

4. Follow the [CI workflow](../.github/workflows/ci.yml) for the tag. Each runner packages AMD64 and ARM64 binaries and runs the integration tests against its native archive. Once both runners pass, the publish job verifies all four checksums and creates the GitHub release with the tagged notes.
5. Verify that `gh release view v0.1.0 --json assets --jq '.assets[].name'` lists four archives and four checksums. Follow the [binary installation instructions](../README.md#release-binary) in an empty directory and check that `dragoon --version` prints `dragoon v0.1.0`.

Use the new version everywhere for subsequent releases. If publication fails, inspect GitHub Releases for a partial draft before retrying. Keep published tags fixed and ship corrections under a new version.
