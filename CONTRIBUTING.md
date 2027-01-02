# Contributing to Agent Identity Management

Thank you for your interest in contributing to the Agent Identity Management (AIM) platform! This document provides guidelines and instructions for contributing to this open-source project.

## 🌟 Ways to Contribute

- **Report Bugs**: Found a bug? Open an issue with detailed reproduction steps
- **Suggest Features**: Have an idea? Open an issue to discuss it
- **Improve Documentation**: Help make our docs clearer and more comprehensive
- **Submit Code**: Fix bugs, implement features, or improve performance
- **Review Pull Requests**: Help review and test community contributions

## 🚀 Getting Started

### Prerequisites

- **Go**: 1.25 or higher
- **Node.js**: 20.19+ or 22.13+
- **PostgreSQL**: 16 or higher
- **Docker**: (optional) for containerized development
- **Git**: for version control

### Setting Up Development Environment

1. **Fork and Clone**
   ```bash
   git clone https://github.com/YOUR_USERNAME/agent-identity-management.git
   cd agent-identity-management
   ```

2. **Install Dependencies**
   ```bash
   # Backend dependencies
   cd apps/backend
   go mod download

   # Frontend dependencies
   cd ../web
   npm install
   ```

3. **Set Up Database**
   ```bash
   # Using Docker Compose (recommended)
   docker compose up -d postgres

   # Run migrations
   cd apps/backend
   go run cmd/server/main.go migrate
   ```

4. **Configure Environment**
   ```bash
   # Backend
   cp apps/backend/.env.example apps/backend/.env
   # Edit .env with your configuration

   # Frontend
   cp apps/web/.env.example apps/web/.env.local
   # Edit .env.local with your configuration
   ```

5. **Run Development Servers**
   ```bash
   # Terminal 1: Backend
   cd apps/backend
   go run cmd/server/main.go

   # Terminal 2: Frontend
   cd apps/web
   npm run dev
   ```

6. **Access the Application**
   - Frontend: http://localhost:3000
   - Backend API: http://localhost:8080
   - API Documentation: http://localhost:8080/swagger

## 📝 Development Guidelines

### Code Style

**Go Backend**:
- Follow [Effective Go](https://golang.org/doc/effective_go.html) guidelines
- Use `gofmt` for formatting
- Run `go vet` and `golint` before committing
- Write meaningful variable and function names
- Add comments for complex logic

**TypeScript/React Frontend**:
- Follow the project's ESLint configuration
- Use TypeScript for all new code
- Follow React best practices and hooks guidelines
- Use functional components over class components
- Keep components small and focused

### Testing Requirements

All contributions must include appropriate tests:

**Backend**:
```bash
# Run all tests
go test ./...

# Run with coverage
go test -cover ./...
```

**Frontend**:
```bash
# Run all tests
npm test

# Run with coverage
npm test -- --coverage
```

**TypeScript SDK** (`sdk/typescript`):
```bash
cd sdk/typescript
npm ci
npm test
```

The TypeScript SDK's `npm test` also runs eight of the repository's lint scripts, from
`tests/repo-doc-lints.test.ts`: `scripts/check-public-wording.py` with `python3`, its tests,
`scripts/test-check-public-wording.sh`, and `scripts/test-lint-docs-keyvault-master-key.sh` and
`scripts/test-lint-docs-repo-links.sh` with `bash`, and
`scripts/check-docs-prose.mjs` and its tests, `scripts/test-check-docs-prose.mjs`, and
`scripts/lint-token-literals.mjs` and its tests, `scripts/test-lint-token-literals.mjs`, with `node`. The token
literal lint refuses a tracked file with a token-shaped literal that `scripts/token-literal-allowlist.txt` does
not name, so a pull request that commits one fails the suite. From
`tests/repo-executable-blobs.test.ts` it runs `scripts/lint-no-executable-blobs.py` with `python3`, which
refuses a file in the tree of `HEAD` that starts with a compiled executable's magic bytes, and that lint's
tests, `scripts/test-lint-no-executable-blobs.sh` with `bash`. CI runs this suite on every pull request to
`main`, so a pull request that commits a compiled executable fails it. From `tests/platform-version.test.ts` it
runs `scripts/check-platform-version.mjs` and its tests, `scripts/test-check-platform-version.mjs`, with `node`.
The check refuses a tree whose `apps/web/package.json`, newest `CHANGELOG.md` release section, root
`package-lock.json` or `apps/web/package-lock.json` names another platform version than the root `package.json`, so
a pull request that opens a release section without setting both manifests and both lock files to its version fails
the suite too.
The suite needs `git`, `bash` and `python3` on the `PATH`, and a git checkout of the repository: the link lint
asks `git` which files to read. In a tree without `.git`, such as a source archive, the link lint stops
with "is not the top of a git work tree" and its case fails. Outside any git work tree the executable lint,
which asks `git` for the tree of `HEAD`, refuses to give a verdict, and its case fails too. The link lint
also reads the untracked files that git does not ignore, so an untracked file with a link to the `opena2a`
GitHub account fails that case until the link is changed or the file is removed or ignored.

A test writes only under the temporary folder it is given, and a suite may be run where nothing else can be
written, `/tmp` included. A test makes a folder of its own there and removes it when it ends: `fs.mkdtempSync`
under `os.tmpdir()` in TypeScript, `tempfile` or pytest's `tmp_path` in Python, `t.TempDir()` in Go, `mktemp -d`
in a shell script. It names no fixed path such as `/tmp/my-test`, which every run shares and no run removes.
It does not prove that something was not done by a file that is absent from such a path either: where the path
cannot be written the file is never made, and the test passes whatever the code does. A shell test gives `diff`
two files, not two pipes as in `diff <(sort a) <(sort b)`: the `diff` of macOS copies a pipe to a file under
`/tmp` before it reads it, whatever `TMPDIR` says. One exception stands: the path of a unix socket is capped
near 104 bytes, so a test whose temporary folder is too long for a socket makes that socket's folder under
`/tmp` instead.

`docs/claims.json` lists each statement README.md makes under "What you can do" and each bulleted or numbered
one in `docs/server-features.md`, with the test that proves it. When you add such a statement, write the next
free id directly after it, as in `<!--claim:AIM-SERVER-029-->`, and add its entry; when you reword one, check
that its test still proves it and then update its `textHash`. A statement no test proves is listed with `proof`
`null` and the reason. `node scripts/check-claims.mjs` names what is missing and the hash a changed statement now
has, and prints the count of claims, proven and unproven, when the index holds;
`sdk/typescript/tests/claims-index.test.ts` runs it in the same suite.

A proof has to be a test a job runs. `suites` in the index gives, for each folder of proofs, the command its job
in `.github/workflows/ci.yml` runs there; change the two together. The check fails a proof that the command or
the runner's configuration leaves out: a pytest mark that `sdk/python/pytest.ini` deselects, such as
`integration`, a Java class outside the classes `-Dtest` names, a Go file behind a build tag.

### Commit Message Format

We follow the [Conventional Commits](https://www.conventionalcommits.org/) specification:

```
<type>(<scope>): <subject>

<body>

<footer>
```

**Types**:
- `feat`: New feature
- `fix`: Bug fix
- `docs`: Documentation changes
- `style`: Code style changes (formatting, no logic change)
- `refactor`: Code refactoring
- `test`: Adding or updating tests
- `chore`: Maintenance tasks

**Examples**:
```
feat(auth): add OAuth2 support for Microsoft
fix(api): resolve race condition in token refresh
docs(readme): update installation instructions
test(agents): add integration tests for agent registration
```

**Cherry-picked commits**: a commit landed on `main` from a private branch carries no
`(cherry picked from commit <sha>)` line. That line names a commit nobody outside the private branch can see, so it
tells a reader of the public history nothing. Cherry-pick without `-x`, and if a commit already carries the line,
remove it with `git commit --amend` before the commit lands. Published history is not rewritten for this: the commits
already on `main` that carry the line keep it.

## Tag conventions

This repository ships multiple independently versioned artifacts (the platform itself and three language SDKs). Tags use per-package prefixes so each artifact has its own release timeline and so the release workflow can filter cleanly.

| Artifact | Tag prefix | Example | Source of truth for version |
|---|---|---|---|
| Platform (backend + frontend release artifacts) | `platform-v` | `platform-v1.0.0` | root `package.json`; `apps/web/package.json`, the `package-lock.json` beside each and the newest release section of `CHANGELOG.md` carry the same version |
| Python SDK | `sdk-py-v` | `sdk-py-v1.23.0` | `sdk/python/VERSION` |
| TypeScript SDK | `sdk-ts-v` | `sdk-ts-v1.0.0` | `sdk/typescript/package.json` |
| Java SDK | `sdk-java-v` | `sdk-java-v2.0.0` | `sdk/java/VERSION` and `sdk/java/pom.xml` |

**Bare `v<X.Y.Z>` tags are retired for new releases.** Historical bare tags from `v0.2.0` through `v1.23.0` remain in the tag history as immutable artifacts. They were de-facto Python SDK releases despite the ambiguous naming, and removing them would break external references. Do not create new bare-`v*` tags.

**Cutting a release:**

A platform release is tagged from a commit whose `package.json` and `apps/web/package.json` carry the release's
version as `version`, whose root `package-lock.json` and `apps/web/package-lock.json` carry it too, and whose newest
`CHANGELOG.md` release section is that version's (`## [1.0.0] - 2026-06-01` for 1.0.0).
`node scripts/check-platform-version.mjs platform-v<version>` exits 0 on such a commit, and exits 1 when the tag, the
two manifests, the two lock files and the newest release section do not all name one version. Run it on the commit to
be tagged before pushing the tag.

```bash
# Platform (example: cutting 1.0.0)
node scripts/check-platform-version.mjs platform-v1.0.0
git tag -a platform-v1.0.0 -m "Platform v1.0.0"
git push origin platform-v1.0.0

# Python SDK (example: cutting 1.23.0)
git tag -a sdk-py-v1.23.0 -m "Python SDK v1.23.0"
git push origin sdk-py-v1.23.0
```

The `.github/workflows/release.yml` workflow runs on a push of a tag with any of these four prefixes. A platform tag generates SBOMs. An SDK tag publishes that SDK, to PyPI, npm or Maven Central, at the version its source of truth carries, and the job fails when the tag names another version. A published version cannot be changed or taken back, so push an SDK tag only from a commit of `main` whose checks pass.

## 🔄 Pull Request Process

1. **Create a Branch**
   ```bash
   git checkout -b feature/your-feature-name
   # or
   git checkout -b fix/bug-description
   ```

2. **Make Your Changes**
   - Write code following our style guidelines
   - Add tests for new functionality
   - Update documentation as needed
   - Ensure all tests pass

3. **Commit Your Changes**
   ```bash
   git add .
   git commit -m "feat(scope): description of changes"
   ```

4. **Push to Your Fork**
   ```bash
   git push origin feature/your-feature-name
   ```

5. **Open a Pull Request**
   - Go to the original repository on GitHub
   - Click "New Pull Request"
   - Select your fork and branch
   - Fill out the PR template with:
     - Clear description of changes
     - Related issue numbers
     - Screenshots (if UI changes)
     - Testing steps

6. **Address Review Feedback**
   - Respond to comments
   - Make requested changes
   - Push updates to your branch

7. **Merge**
   - Once approved, a maintainer will merge your PR
   - Delete your branch after merge

## License of contributions

This project is licensed under the Apache License 2.0 (see [LICENSE](LICENSE)), and contributions are accepted
under the same licence. By contributing, you agree that your contributions are licensed under the Apache License 2.0.

## Sign your work

Every commit of a contribution carries a sign-off line with your name and email address:

```
Signed-off-by: Your Name <your.email@example.com>
```

`git commit -s` adds the line, using the `user.name` and `user.email` of your git configuration. By signing off a
commit, you certify the [Developer Certificate of Origin 1.1](https://developercertificate.org), which reads:

```
Developer Certificate of Origin
Version 1.1

Copyright (C) 2004, 2006 The Linux Foundation and its contributors.

Everyone is permitted to copy and distribute verbatim copies of this
license document, but changing it is not allowed.


Developer's Certificate of Origin 1.1

By making a contribution to this project, I certify that:

(a) The contribution was created in whole or in part by me and I
    have the right to submit it under the open source license
    indicated in the file; or

(b) The contribution is based upon previous work that, to the best
    of my knowledge, is covered under an appropriate open source
    license and I have the right under that license to submit that
    work with modifications, whether created in whole or in part
    by me, under the same open source license (unless I am
    permitted to submit under a different license), as indicated
    in the file; or

(c) The contribution was provided directly to me by some other
    person who certified (a), (b) or (c) and I have not modified
    it.

(d) I understand and agree that this project and the contribution
    are public and that a record of the contribution (including all
    personal information I submit with it, including my sign-off) is
    maintained indefinitely and may be redistributed consistent with
    this project or the open source license(s) involved.
```

No contributor licence agreement is asked for: the sign-off is all. The code licence does not license the names
and logos of the project; the Apache License 2.0 grants no permission to use them (section 6 of the licence).

## 🐛 Reporting Bugs

When reporting bugs, please include:

- **AIM Version**: Which version are you using?
- **Environment**: OS, Go version, Node version
- **Steps to Reproduce**: Detailed steps to reproduce the issue
- **Expected Behavior**: What should happen?
- **Actual Behavior**: What actually happens?
- **Error Messages**: Full error messages and stack traces
- **Screenshots**: If applicable

## 💡 Suggesting Features

When suggesting features:

- **Use Case**: Describe the problem this feature solves
- **Proposed Solution**: Your idea for how to implement it
- **Alternatives**: Other solutions you've considered
- **Additional Context**: Any other relevant information

## 📚 Documentation

Good documentation is crucial! When contributing docs:

- Use clear, concise language
- Include code examples
- Add screenshots for UI features
- Update the DOCUMENTATION_INDEX.md
- Check for spelling and grammar

## 🔒 Security

If you discover a security vulnerability:

1. **DO NOT** open a public issue
2. Email info@opena2a.org with details
3. Wait for confirmation before disclosing publicly

## 📜 Code of Conduct

This project follows the [Contributor Covenant Code of Conduct](https://www.contributor-covenant.org/version/2/1/code_of_conduct/). By participating, you are expected to uphold this code.

## 📞 Getting Help

- **GitHub Discussions**: For questions and general discussions
- **GitHub Issues**: For bug reports and feature requests
- **Documentation**: Check our [documentation](./docs)
- **Examples**: See [examples](./docs/examples) for usage patterns

## 🏗️ Project Structure

```
agent-identity-management/
├── apps/
│   ├── backend/          # Go backend
│   │   ├── cmd/          # Main applications
│   │   ├── internal/     # Private application code
│   │   ├── migrations/   # Database migrations
│   │   └── tests/        # Backend tests
│   └── web/              # Next.js frontend
│       ├── app/          # App Router pages
│       ├── components/   # React components
│       ├── lib/          # Utilities
│       └── __tests__/    # Frontend tests
├── docs/                 # Documentation
├── infrastructure/       # Deployment configurations
└── tests/                # E2E tests
```

## 🎯 Development Priorities

Current focus areas for contributions:

1. **Testing**: Increase test coverage
2. **Documentation**: Improve user guides and examples
3. **Performance**: Optimize API response times
4. **Security**: Enhance security features
5. **Integrations**: Add third-party integrations

## ✅ Quality Checklist

Before submitting a PR, ensure:

- [ ] Code follows project style guidelines
- [ ] All tests pass locally
- [ ] New code has test coverage
- [ ] Documentation is updated
- [ ] Commit messages follow convention
- [ ] No sensitive data in commits
- [ ] PR description is clear and complete

## 🙏 Thank You!

Your contributions make AIM better for everyone. We appreciate your time and effort in improving this project!

---

**Questions?** Open an issue or start a discussion. We're here to help!

**License**: This project is licensed under the Apache License 2.0 (Apache-2.0) - see [LICENSE](LICENSE) for details.
