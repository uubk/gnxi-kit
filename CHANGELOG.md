# Changelog

## [2.0.1](https://github.com/uubk/gnxi-kit/compare/v2.0.0...v2.0.1) (2026-12-18)


### Bug Fixes

* use the /v2 module path ([555efff](https://github.com/uubk/gnxi-kit/commit/555efff66989f9a0cfec50434aab84f4e06d7c97))
* use the /v2 module path ([13015a6](https://github.com/uubk/gnxi-kit/commit/13015a60987cd6b8d4031afea5f52a424ccdb576))

## [2.0.0](https://github.com/uubk/gnxi-kit/compare/v1.1.0...v2.0.0) (2026-12-18)


### ⚠ BREAKING CHANGES

* Remove -insecure and -allow-cleartext-credentials, access.Flags.Insecure and Cleartext, and access.FlagInsecure and FlagCleartext. Supply -tls and always serve TLS. An empty TLS location generates and retains a self-signed identity.

### Features

* require gateway TLS and let Certz install initial client trust ([5b67344](https://github.com/uubk/gnxi-kit/commit/5b67344f4e83e0b71cba2e9313421e3bb7135315))

## [1.1.0](https://github.com/uubk/gnxi-kit/compare/v1.0.0...v1.1.0) (2026-12-12)


### ⚠ BREAKING CHANGES

* metrics.Serve returns an error, nil once ctx is done.

### Features

* add gnmiclient package ([9affe30](https://github.com/uubk/gnxi-kit/commit/9affe3007a83a82e5dca50bcd62854025bb8f0e4))
* add syslog package ([ec87d7d](https://github.com/uubk/gnxi-kit/commit/ec87d7dc08134bfd9f22fce996c8f9c3fe14b2a9))
* add TLS.LoadPair and name a missing TLS file ([6039752](https://github.com/uubk/gnxi-kit/commit/60397523286c55a0ed24d1750f5d3e9a6dd6e59c))
* let collectors give metric samples their own time ([1022884](https://github.com/uubk/gnxi-kit/commit/1022884b4932daad170f360eda78ca610b0ac016))
* open a store without creating its directory ([7ff0b76](https://github.com/uubk/gnxi-kit/commit/7ff0b7632f65d8ab29ddd6cca018e509b0150aa7))


### Bug Fixes

* bound concurrent scrapes of /metrics ([6119671](https://github.com/uubk/gnxi-kit/commit/611967158f391dc6b305a9e1b1d5bbae78d665b0))
* report withdrawn state and per-model times in streams ([a2bad7a](https://github.com/uubk/gnxi-kit/commit/a2bad7a0b6e2c4957a72080d1297341353b95526))
* return the error of metrics.Serve ([6fb9718](https://github.com/uubk/gnxi-kit/commit/6fb9718797d5d593d65546eacaf28c539a17f9d6))
* time the first samples on the server clock ([6b89e64](https://github.com/uubk/gnxi-kit/commit/6b89e64aa192a59a16ebe65a2d8dc0024dfb10db))
* write a metrics scrape in chunks ([f8d0fa6](https://github.com/uubk/gnxi-kit/commit/f8d0fa6a74af4ddd411cfa2c6e33e085bfaf8945))


### Miscellaneous Chores

* release 1.1.0 ([f8ddeda](https://github.com/uubk/gnxi-kit/commit/f8ddeda44fdef93e4c387f7be456e21be49f9b7b))

## 1.0.0 (2026-12-08)


### Features

* Initial import ([7fa78d4](https://github.com/uubk/gnxi-kit/commit/7fa78d4851c086489d6b83412af5e2fecda57547))
