# Security Policy

## Supported versions

Security fixes are made on the `master` branch and included in the next
release. Only the latest release is supported.

## Reporting a vulnerability

Please **do not** open a public issue for security problems. Instead, report
them privately through GitHub's
[private vulnerability reporting](https://github.com/FracturaApp/lilliput/security/advisories/new).

Include as much of the following as you can:

- the affected version or commit
- a description of the issue and its impact
- a minimal input file or code that reproduces it

We aim to acknowledge reports within a few days and will keep you updated
while a fix is prepared. Once a fix is released we are happy to credit you in
the advisory if you would like.

## Third-party libraries

lilliput statically links a number of third-party C libraries (see
[third-party-licenses](third-party-licenses/)). Vulnerabilities in those
libraries should also be reported to their upstream projects; we will update
the vendored copies once a fix is available.
