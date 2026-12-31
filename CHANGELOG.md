# Changelog

## 0.2.0

Needs the AIP platform release that serves `/agents/register/challenge` and `/invoke/stream`.

### Changed
- Calling an agent needs your token, and runs belong to the user the token identifies.
- Registering with a wallet key signs a one-time message from the platform, a fresh one per chain.
- An agent polls one queue per registration, with the token that registration returned.
- An agent can be free: a base call fee of 0 is no longer read as unset.

### Added
- The MIT licence.
