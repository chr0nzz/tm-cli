> [!IMPORTANT]
> **This PR must target the `dev` branch.** `main` only moves on releases. If the base branch above says `main`, change it to `dev` (the base dropdown next to the PR title).

## Summary

<!-- What does this PR do? Link the issue it addresses if applicable. -->

Closes chr0nzz/traefik-manager#

## Type of change

- [ ] Bug fix
- [ ] New feature
- [ ] Docs update
- [ ] Refactor / cleanup

## Testing

<!-- How did you test this? Which install modes did you try? -->

- [ ] `go test ./...` passes
- [ ] Tried the change on a real install, in a VM or on a throwaway host
- [ ] Regenerated `testdata/golden` if the generated files changed, and checked the diff

## Security

For a vulnerability that is not fixed yet, stop here and report it privately: see [SECURITY.md](https://github.com/chr0nzz/tm-cli/security/policy).

- [ ] No secrets, tokens or keys in code, logs, responses or test data
- [ ] Nothing runs as root from a file, path or variable another user can change
- [ ] Downloads are verified, and generated files give only the access they need
- [ ] Tested that bad or untrusted input is refused
- [ ] Not applicable: the change cannot affect any of these

## Checklist

- [ ] PR targets the `dev` branch (never `main`)
- [ ] Opened a matching PR for `docs/tm-cli.md` in [traefik-manager](https://github.com/chr0nzz/traefik-manager) if behaviour changed
- [ ] No code comments, commented-out code or debug statements left in
