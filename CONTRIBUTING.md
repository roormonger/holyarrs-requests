# Contributing

The [Silo contribution guide](https://github.com/Silo-Server/.github/blob/main/CONTRIBUTING.md)
applies here, including the AI disclosure block for issues and pull requests.

Before opening a pull request, run:

```sh
go vet ./...
go test ./...
```

## Release

1. Open a pull request that sets `version` in `manifest.json` and merge it.
2. Tag that merge commit on `main` and push the tag:

   ```sh
   git tag v0.1.1 <commit that changed manifest.json>
   git push origin v0.1.1
   ```

[`release.yml`](.github/workflows/release.yml) calls the shared Silo plugin
release workflow, which builds, signs and publishes the `plugin-<os>-<arch>`
binaries. It fails if the tag is not `v<semver>`, does not match
`manifest.json`, or is not the commit on `main` that changed `version`.
Never move or delete a pushed tag; release the next version instead.
