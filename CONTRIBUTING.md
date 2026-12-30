# Contributing to Anthesis

Thank you for your interest in contributing to Anthesis! This document provides guidelines and information for contributors.

## Code of Conduct

By participating in this project, you agree to maintain a respectful and inclusive environment for all contributors.

## Getting Started

### Prerequisites

- Go 1.25 or later
- Git

### Setting up the Development Environment

1. Fork the repository on GitHub
2. Clone your fork locally:
   ```bash
   git clone https://github.com/<your-username>/Anthesis.git
   cd Anthesis
   ```
3. Download dependencies:
   ```bash
   go mod download
   ```

## Development Workflow

### Making Changes

1. Create a new branch for your changes:
   ```bash
   git checkout -b feature/your-feature-name
   ```

2. Make your changes following the coding standards

3. Write or update tests for your changes

4. Run tests and ensure they pass:
   ```bash
   go test ./...
   ```

5. Run the linter (if installed):
   ```bash
   golangci-lint run
   ```

6. Format your code:
   ```bash
   go fmt ./...
   ```

### Commit Guidelines

- Sign off every commit with `git commit -s` to certify the [Developer Certificate of Origin](https://developercertificate.org/)
- Use clear and meaningful commit messages
- Follow the conventional commit format:
  ```
  type(scope): description
  
  [optional body]
  
  [optional footer]
  ```

Examples:
- `feat(cli): add new apply command`
- `fix(executor): resolve module dependency issue`
- `docs(readme): update installation instructions`

### Pull Request Process

1. Push your changes to your fork:
   ```bash
   git push origin feature/your-feature-name
   ```

2. Create a pull request on GitHub

3. Ensure your PR description clearly describes the changes and motivation

4. Link any relevant issues

5. Wait for review and address any feedback

## Coding Standards

### Go Code Style

- Follow standard Go conventions and idioms
- Use `gofmt` to format your code
- Write meaningful variable and function names
- Add comments for exported functions and types

### Testing

- Write unit tests for new functionality
- Maintain or improve test coverage
- Use table-driven tests where appropriate
- Use the `testify` library for assertions

Example test structure:
```go
func TestFunctionName(t *testing.T) {
    tests := []struct {
        name     string
        input    string
        expected string
        wantErr  bool
    }{
        {
            name:     "valid input",
            input:    "test",
            expected: "expected",
            wantErr:  false,
        },
    }

    for _, tt := range tests {
        t.Run(tt.name, func(t *testing.T) {
            result, err := FunctionName(tt.input)
            
            if tt.wantErr {
                assert.Error(t, err)
            } else {
                assert.NoError(t, err)
                assert.Equal(t, tt.expected, result)
            }
        })
    }
}
```

### Fuzzing

Go native fuzz targets live alongside the package tests and their seed corpora
run on every `go test ./...` invocation. To fuzz a target longer:

```bash
go test -fuzz=FuzzParseBytes -fuzztime=30s ./internal/playbook
go test -fuzz=FuzzParseInventoryConfigs -fuzztime=30s ./internal/inventory
go test -fuzz=FuzzParseSelector -fuzztime=30s ./internal/inventory
go test -fuzz=FuzzEvaluateCondition -fuzztime=30s ./internal/condition
go test -fuzz=FuzzSubstituteVariables -fuzztime=30s ./internal/executor
go test -fuzz=FuzzImportedMacroPaths -fuzztime=30s ./internal/agent
```

Crash inputs discovered by the fuzzer are written to `testdata/fuzz/<FuzzName>/`
and should be committed with the fix. Fuzz targets must not read local files or
touch the network; use `fstest.MapFS` or similar in-memory fixtures instead.

### Dependencies

- Direct Go dependencies are tracked in `go.mod` and `go.sum`; keep them minimal and prefer the standard library or existing dependencies
- Run `go mod tidy` after adding, removing, or upgrading a dependency
- Dependabot checks Go modules, GitHub Actions, and the Docker base image weekly
- New dependencies must pass `go vet ./...` and `go test -race ./...` in CI

### Documentation

- Update documentation for user-facing changes
- Add or update code comments for complex logic
- Include examples where helpful
- Update the README if adding new features

## Project Structure

```
anthesis/
├── cmd/anthesis/           # Main application entry point
├── internal/
│   ├── agent/             # Pull-mode agent
│   ├── cli/               # CLI commands and interface
│   ├── condition/         # `when` condition evaluation
│   ├── config/            # Configuration loading
│   ├── connector/         # Connection interfaces and local connector
│   ├── container/         # Dependency wiring
│   ├── diagnostic/        # Structured error messages
│   ├── executor/          # Playbook execution engine
│   ├── inventory/         # Inventory management
│   ├── logger/            # Logging utilities
│   ├── module/            # Module system and built-in modules
│   ├── playbook/          # Playbook parsing and validation
│   ├── ssh/               # SSH connector
│   ├── winrm/             # WinRM connector
│   └── web/               # Web interface and scheduler
│       ├── templates/     # HTML templates (embedded in the binary)
│       └── scheduler.go   # Scheduled job management
├── deploy/ scripts/       # systemd unit and install script
├── examples/              # Example configurations
└── docs/                  # Documentation
                           # (tests live next to the code as *_test.go)
```

## Types of Contributions

### Bug Reports

When reporting bugs, please include:
- Go version
- Operating system
- Steps to reproduce
- Expected behavior
- Actual behavior
- Any relevant logs or error messages

### Feature Requests

When requesting features:
- Clearly describe the use case
- Explain how it fits with the project goals
- Consider providing a design proposal for larger features

### Code Contributions

We welcome contributions in these areas:
- Bug fixes
- New modules
- Performance improvements
- Documentation improvements
- Test coverage improvements

## Module Development Guidelines

When creating new modules for Anthesis, please follow these guidelines to ensure quality, maintainability, and cross-platform compatibility:

### 1. Implement the `Module` Interface
All modules must implement the following interface:
```go
type Module interface {
    Name() string
    Apply(ctx context.Context, config any) (*ApplyResult, error)
    Plan(ctx context.Context, config any) (*PlanResult, error)
    Validate(config any) error
}
```

### 2. Cross-Platform Requirements
- **Platform Independence:** Modules should work on every target OS they can reasonably support (Linux, Windows, macOS). Document any platform limitation clearly; several built-in modules are Linux-only (e.g. `sysctl`).
- **No Hardcoded Paths:** Avoid hardcoded file paths or OS-specific commands. Use Go's `os` and `filepath` packages for path manipulation and environment detection.
- **Shell Commands:** If you must invoke shell commands, ensure they are available on all platforms or provide platform-specific implementations using Go's build tags or runtime checks.
- **File Permissions:** Be mindful of file permission differences between platforms. Use Go's abstractions where possible.
- **Testing:** Test modules on all supported platforms. Use CI or request help from maintainers if you lack access to a platform.
- **Dependencies:** Minimize external dependencies. If required, ensure they are available and installable on all platforms.

### 2.1 Module implementation best practices
- Keep `Validate`, `Plan`, and `Apply` separate.
  - `Validate(config interface{}) error` should verify configuration syntax and required values without side effects.
  - `Plan(ctx context.Context, config interface{}) (*PlanResult, error)` should compute expected changes deterministically.
  - `Apply(ctx context.Context, config interface{}) (*ApplyResult, error)` should perform only the minimal required changes and return a clear result.
- Normalize incoming configuration into a typed struct using a helper like `parseConfig(config any) (*YourConfig, error)`.
  - This keeps config handling consistent and avoids repeated `map[string]interface{}` logic.
- Use shared module helpers from `internal/module/helper_config.go`:
  - `module.ValidateConfigMap(moduleName, config)`
  - `module.ParseRequiredStringField(...)`
  - `module.ParseOptionalStringField(...)`
  - `module.ParseOptionalBoolField(...)`
  - `module.ParseOptionalBoolPtrField(...)`
  - `module.ParseOptionalIntField(...)`
  - `module.ParseOptionalStringSliceField(...)`
  - `module.ParseOptionalStringMapField(...)`
- Use `module.GetTargetHostCtx(ctx, config, connManager, logger)` to resolve host connection and OS metadata.
- Prefer `connector.Connection` and `ExecuteEscalatedCommand` for command execution instead of raw SSH/WinRM plumbing.
- Make modules idempotent by comparing current state to desired state before applying changes.
- Avoid direct OS-specific assumptions; if a module only supports a platform, document that limitation clearly.
- Return actionable diagnostic errors and include help or docs links when appropriate.
- Keep module-specific code small and reusable by extracting repeated validation and parsing helpers.

### 3. Testing and Documentation
- Add comprehensive unit and integration tests for your module.
- Document the module configuration, expected behavior, and any platform-specific notes.
- Provide usage examples in the documentation.

### 4. Error Handling
- Return clear, actionable error messages.
- Handle partial failures gracefully and document any limitations.

### 5. Code Review Checklist
- [ ] Implements the `Module` interface
- [ ] Platform support tested and limitations documented
- [ ] Comprehensive tests and documentation

For questions or help with cross-platform development, open an issue or ask in GitHub Discussions.

## Release Process

Anthesis follows [Semantic Versioning](https://semver.org/). A release is a git tag `vX.Y.Z` pushed from the default branch; CI builds and publishes the Docker image automatically. There are no version numbers to edit by hand: `anthesis --version` is injected from the tag at build time (`internal/version`), and release notes live in the GitHub Release, not a CHANGELOG.md.

Pick the number from the commits since the last tag (Conventional Commit prefixes map directly):

| Commits since last tag | Bump  | Typical prefixes |
| ---------------------- | ----- | ---------------- |
| Breaking change        | major | `feat!:`, `fix!:`, `BREAKING CHANGE:` |
| New feature            | minor | `feat:` |
| Fixes only             | patch | `fix:` |

Maintainers tag the release; contributors should ensure all tests pass on supported platforms.

## Getting Help

- Open an issue for questions
- Join discussions in GitHub Discussions
- Check existing documentation

## Recognition

Contributors will be recognized in:
- Release notes for significant contributions
- GitHub contributor statistics

Thank you for contributing to Anthesis!
