# Releasing

Releases are built from a tag on `main`. A published version is permanent: never change, replace, or reuse its tag or release files.

## Publish a release

1. Make sure the commit on `main` is green in CI and contains everything for the release.
2. Choose a new semantic version. For the first release, create and push the tag:
   ```sh
   git tag v0.1.0 && git push origin v0.1.0
   ```
3. Wait for the **Release** workflow. It validates the tag, runs lint and tests, builds the packages, and creates a draft GitHub release.
4. Open the draft and check its notes and files. Tags with a pre-release suffix, such as `v0.1.0-rc1`, are marked as pre-releases.
5. Publish the GitHub release. The Terraform Registry notices the published release automatically; no separate Registry upload is needed.

## The first release

Run `make release-check` and `make vuln` before tagging. After the GitHub release is published, an owner of the GitHub organization signs in to the Terraform Registry with GitHub, opens **Publish > Provider**, and chooses this repository. Later releases are found automatically.

## Signing secrets

The repository needs two GitHub Actions secrets:

- `GPG_PRIVATE_KEY`: the private half of the release signing key.
- `PASSPHRASE`: the passphrase for that key.

Keep both secret and never put them in the repository. An owner of the GitHub organization adds the public half of the key to the provider's signing keys in the Terraform Registry so users can verify release signatures.

## If something is wrong

Before the release is published, delete the draft release and delete the tag locally and on GitHub. Fix the problem on `main`, then tag the intended commit again.

After publication, leave the version and its files unchanged. Fix the problem on `main` and release a new version instead.
