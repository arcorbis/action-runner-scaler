# Changelog

## [3.4.1](https://github.com/arcorbis/action-runner-scaler/compare/v3.4.0...v3.4.1) (2026-12-29)


### Bug Fixes

* **logging:** log a job that failed as information ([#221](https://github.com/arcorbis/action-runner-scaler/issues/221)) ([de819fd](https://github.com/arcorbis/action-runner-scaler/commit/de819fdcbadb7a5b19e95f58bf4929af42137305))

## [3.4.0](https://github.com/arcorbis/action-runner-scaler/compare/v3.3.0...v3.4.0) (2026-12-26)


### Features

* **runner:** add large-lm and xsmall-xhm, and fit image and e2e ([#216](https://github.com/arcorbis/action-runner-scaler/issues/216)) ([9786416](https://github.com/arcorbis/action-runner-scaler/commit/97864163b4146ac1c73700f352a21254dd46fb0f))

## [3.3.0](https://github.com/arcorbis/action-runner-scaler/compare/v3.2.1...v3.3.0) (2026-12-26)


### Features

* **scaler:** name the job beside the resources of its runner ([#213](https://github.com/arcorbis/action-runner-scaler/issues/213)) ([83bfe88](https://github.com/arcorbis/action-runner-scaler/commit/83bfe88eca234b908a7f6e7289351240238e48f0))


### Bug Fixes

* **podman:** restart a machine that no longer answers ([#211](https://github.com/arcorbis/action-runner-scaler/issues/211)) ([b74dba1](https://github.com/arcorbis/action-runner-scaler/commit/b74dba176d05cd511b2d7eb8d80aacc590906417))

## [3.2.1](https://github.com/arcorbis/action-runner-scaler/compare/v3.2.0...v3.2.1) (2026-12-25)


### Bug Fixes

* **scaler:** announce the free room of the host to github ([#206](https://github.com/arcorbis/action-runner-scaler/issues/206)) ([fdc2c57](https://github.com/arcorbis/action-runner-scaler/commit/fdc2c57af47982c8b8b09b5afd7152fc2bc8fba3))
* **service:** let rootless podman start from the systemd unit ([#205](https://github.com/arcorbis/action-runner-scaler/issues/205)) ([16a5df4](https://github.com/arcorbis/action-runner-scaler/commit/16a5df4cda20d268e175bb43459c12fc8aa61a61))

## [3.2.0](https://github.com/arcorbis/action-runner-scaler/compare/v3.1.0...v3.2.0) (2026-12-24)


### Features

* **runner:** start containers in a class of its own ([#202](https://github.com/arcorbis/action-runner-scaler/issues/202)) ([917f5bd](https://github.com/arcorbis/action-runner-scaler/commit/917f5bd666fb37ed0ba88257da1a74964acc6f07))

## [3.1.0](https://github.com/arcorbis/action-runner-scaler/compare/v3.0.1...v3.1.0) (2026-12-24)


### Features

* **runner:** serve an image class that builds container images ([#199](https://github.com/arcorbis/action-runner-scaler/issues/199)) ([9433811](https://github.com/arcorbis/action-runner-scaler/commit/943381136ebfb0fae0ddc7c8d514de1ea814829b))

## [3.0.1](https://github.com/arcorbis/action-runner-scaler/compare/v3.0.0...v3.0.1) (2026-12-22)


### Bug Fixes

* **scaler:** keep the queued jobs once a runner exits ([#182](https://github.com/arcorbis/action-runner-scaler/issues/182)) ([2ed17c5](https://github.com/arcorbis/action-runner-scaler/commit/2ed17c5a6690ce6efe361711dc79aa4f55fd472b))

## [3.0.0](https://github.com/arcorbis/action-runner-scaler/compare/v2.2.0...v3.0.0) (2026-12-22)


### ⚠ BREAKING CHANGES

* **scaler:** classes is a list of class names, and the new capacity object, with cpus and memory_gib, is required. The map of class to maximum is refused with an error that names the change. A class whose single runner does not fit in capacity is refused. small is now 2 CPUs and 4 GiB, and medium 3 CPUs and 6 GiB.

### Features

* **podman:** report the working set of each runner container ([#177](https://github.com/arcorbis/action-runner-scaler/issues/177)) ([d1ba8c6](https://github.com/arcorbis/action-runner-scaler/commit/d1ba8c6c2b41f05dc1ca1dc3ad3bff9323abd074))
* **scaler:** share one cpu and memory budget across runner classes ([#176](https://github.com/arcorbis/action-runner-scaler/issues/176)) ([61a883f](https://github.com/arcorbis/action-runner-scaler/commit/61a883fa6c77fb393a9200612ec95ab348d4479f))


### Bug Fixes

* **cli:** let stop finish when only containers podman cannot remove stay ([#180](https://github.com/arcorbis/action-runner-scaler/issues/180)) ([b317ed4](https://github.com/arcorbis/action-runner-scaler/commit/b317ed4b24eec925a08be856a8f02d8a53a7fd99))
* **scaler:** remove dead containers instead of adopting them ([#175](https://github.com/arcorbis/action-runner-scaler/issues/175)) ([48384cf](https://github.com/arcorbis/action-runner-scaler/commit/48384cf342750bf290b2a086d582041a36bd7027)), closes [#174](https://github.com/arcorbis/action-runner-scaler/issues/174)

## [2.2.0](https://github.com/arcorbis/action-runner-scaler/compare/v2.1.1...v2.2.0) (2026-12-22)


### Features

* **cli:** add a kill-all command for managed runners ([837c29c](https://github.com/arcorbis/action-runner-scaler/commit/837c29ca7c8ec69505a0139eb667f869c7095428))
* **cli:** start and restart the service, and stop an unloaded one ([837c29c](https://github.com/arcorbis/action-runner-scaler/commit/837c29ca7c8ec69505a0139eb667f869c7095428))
* **scaler:** hand busy runners over to the new process at a restart ([837c29c](https://github.com/arcorbis/action-runner-scaler/commit/837c29ca7c8ec69505a0139eb667f869c7095428))
* **scaler:** log the cause of a runner's error exit ([837c29c](https://github.com/arcorbis/action-runner-scaler/commit/837c29ca7c8ec69505a0139eb667f869c7095428))
* **scaler:** log the sequence of actions after the host wakes ([837c29c](https://github.com/arcorbis/action-runner-scaler/commit/837c29ca7c8ec69505a0139eb667f869c7095428))
* **scaler:** warn when a runner is not online after it starts ([837c29c](https://github.com/arcorbis/action-runner-scaler/commit/837c29ca7c8ec69505a0139eb667f869c7095428))


### Bug Fixes

* **logging:** name the cause of a failure in error logs ([837c29c](https://github.com/arcorbis/action-runner-scaler/commit/837c29ca7c8ec69505a0139eb667f869c7095428))
* **podman:** stop the network helper that an earlier start left behind ([837c29c](https://github.com/arcorbis/action-runner-scaler/commit/837c29ca7c8ec69505a0139eb667f869c7095428))
* **podman:** use the connection of the configured machine ([837c29c](https://github.com/arcorbis/action-runner-scaler/commit/837c29ca7c8ec69505a0139eb667f869c7095428))
* **scaler:** bring the runners back after the host wakes ([837c29c](https://github.com/arcorbis/action-runner-scaler/commit/837c29ca7c8ec69505a0139eb667f869c7095428))
* **scaler:** deregister an idle runner before the wake stops it ([837c29c](https://github.com/arcorbis/action-runner-scaler/commit/837c29ca7c8ec69505a0139eb667f869c7095428))
* **service:** preserve the podman machine across a scaler restart ([837c29c](https://github.com/arcorbis/action-runner-scaler/commit/837c29ca7c8ec69505a0139eb667f869c7095428))
* **tart:** end the ssh session of a vm that stops answering ([837c29c](https://github.com/arcorbis/action-runner-scaler/commit/837c29ca7c8ec69505a0139eb667f869c7095428))
* **tart:** keep the ready pipe out of the programs of the supervisor ([837c29c](https://github.com/arcorbis/action-runner-scaler/commit/837c29ca7c8ec69505a0139eb667f869c7095428))
* **tart:** kill the process group of a supervisor that fails to start ([837c29c](https://github.com/arcorbis/action-runner-scaler/commit/837c29ca7c8ec69505a0139eb667f869c7095428))
* **tart:** remove stopped clones instead of waiting on them ([837c29c](https://github.com/arcorbis/action-runner-scaler/commit/837c29ca7c8ec69505a0139eb667f869c7095428))
* **tart:** supervise runner sessions across scaler restarts ([837c29c](https://github.com/arcorbis/action-runner-scaler/commit/837c29ca7c8ec69505a0139eb667f869c7095428))

## [2.1.1](https://github.com/arcorbis/action-runner-scaler/compare/v2.1.0...v2.1.1) (2026-12-19)


### Bug Fixes

* **ci:** set the runner image release test memory limit ([#150](https://github.com/arcorbis/action-runner-scaler/issues/150)) ([a51ae76](https://github.com/arcorbis/action-runner-scaler/commit/a51ae767cf53f9d850175713b06c956eaf5b94b6))

## [2.1.0](https://github.com/arcorbis/action-runner-scaler/compare/v2.0.0...v2.1.0) (2026-12-19)


### Features

* **ci:** open the develop release pull request ([#143](https://github.com/arcorbis/action-runner-scaler/issues/143)) ([0e86ab0](https://github.com/arcorbis/action-runner-scaler/commit/0e86ab0771bb7e280cd993f9b6f764bab1e33d20))
* **runner:** own the runner image and add security scans ([#142](https://github.com/arcorbis/action-runner-scaler/issues/142)) ([3b35e19](https://github.com/arcorbis/action-runner-scaler/commit/3b35e19e57423c903959329e3879e2ee7ef421fc))
* **runner:** report resource usage at job completion ([#148](https://github.com/arcorbis/action-runner-scaler/issues/148)) ([c1cc89d](https://github.com/arcorbis/action-runner-scaler/commit/c1cc89d353c1fe335310a56aaa1cd5f54521e130))

## [2.0.0](https://github.com/arcorbis/action-runner-scaler/compare/v1.5.1...v2.0.0) (2026-12-17)


### ⚠ BREAKING CHANGES

* **credentials:** key_file is required, and a configuration with bitwarden or bootstrap_token_path fails to load. Replace them with key_file.

### Bug Fixes

* **service:** wait for the agent to unload before it loads again ([#137](https://github.com/arcorbis/action-runner-scaler/issues/137)) ([c693c66](https://github.com/arcorbis/action-runner-scaler/commit/c693c66d4511ecaf265537e25bfbe5e741dfa922)), closes [#135](https://github.com/arcorbis/action-runner-scaler/issues/135)


### Code Refactoring

* **credentials:** remove the bitwarden source ([#138](https://github.com/arcorbis/action-runner-scaler/issues/138)) ([517c55e](https://github.com/arcorbis/action-runner-scaler/commit/517c55eb4c5dc6c5ebb8971ec2602fc243ee0e45)), closes [#136](https://github.com/arcorbis/action-runner-scaler/issues/136)

## [1.5.1](https://github.com/arcorbis/action-runner-scaler/compare/v1.5.0...v1.5.1) (2026-12-17)


### Bug Fixes

* **service:** reload the launch agent after an update ([#132](https://github.com/arcorbis/action-runner-scaler/issues/132)) ([33388e3](https://github.com/arcorbis/action-runner-scaler/commit/33388e35f1abb99a97fcf9faa1be95fe283c305a))

## [1.5.0](https://github.com/arcorbis/action-runner-scaler/compare/v1.4.0...v1.5.0) (2026-12-17)


### Features

* **credentials:** read the app key from a file ([#123](https://github.com/arcorbis/action-runner-scaler/issues/123)) ([0ba3678](https://github.com/arcorbis/action-runner-scaler/commit/0ba3678c0519d3e98f3e92216225fe2800c168f8))
* **credentials:** read the key file at each app token ([#125](https://github.com/arcorbis/action-runner-scaler/issues/125)) ([a5e47d8](https://github.com/arcorbis/action-runner-scaler/commit/a5e47d8ddf93cae151198bc95f7e91780a12573e)), closes [#124](https://github.com/arcorbis/action-runner-scaler/issues/124)
* **metrics:** serve prometheus metrics and join the job log lines ([bd5a040](https://github.com/arcorbis/action-runner-scaler/commit/bd5a04087aef0280dcb151ff8add9c9422443fc7))
* **metrics:** serve prometheus metrics and join the job log lines ([#121](https://github.com/arcorbis/action-runner-scaler/issues/121)) ([1c23961](https://github.com/arcorbis/action-runner-scaler/commit/1c239619be6a04bf3df8aebefd43e91ad99377bd))

## [1.4.0](https://github.com/arcorbis/action-runner-scaler/compare/v1.3.0...v1.4.0) (2026-12-12)


### Features

* **scaler:** log jobs and summaries, and recreate a scale set whose labels github kept ([#117](https://github.com/arcorbis/action-runner-scaler/issues/117)) ([981323c](https://github.com/arcorbis/action-runner-scaler/commit/981323c035f86e5653e54227f5b8c2dcf9419951))

## [1.3.0](https://github.com/arcorbis/action-runner-scaler/compare/v1.2.0...v1.3.0) (2026-12-12)


### Features

* **cli:** serve the macos scale set with the tart runtime ([#97](https://github.com/arcorbis/action-runner-scaler/issues/97)) ([1df33fb](https://github.com/arcorbis/action-runner-scaler/commit/1df33fbe97d0255eb4cc5e24fb05c1b790f9086a)), closes [#65](https://github.com/arcorbis/action-runner-scaler/issues/65)
* **config:** read the macos backend ([#96](https://github.com/arcorbis/action-runner-scaler/issues/96)) ([b3a7b10](https://github.com/arcorbis/action-runner-scaler/commit/b3a7b10d0c1d3da2f25714b7e2eee9fae5ef5199)), closes [#63](https://github.com/arcorbis/action-runner-scaler/issues/63)
* **logging:** name every event and its attributes ([#91](https://github.com/arcorbis/action-runner-scaler/issues/91)) ([6bb39df](https://github.com/arcorbis/action-runner-scaler/commit/6bb39df1285d6dbf626d0b2ba6e341e8dff03eb8)), closes [#83](https://github.com/arcorbis/action-runner-scaler/issues/83)
* **logging:** report errors with their chain and code location ([#92](https://github.com/arcorbis/action-runner-scaler/issues/92)) ([75886cb](https://github.com/arcorbis/action-runner-scaler/commit/75886cb6997a72c8eb3ed0d4e386db695643c531)), closes [#84](https://github.com/arcorbis/action-runner-scaler/issues/84)
* **logging:** write log lines in the OpenTelemetry data model ([#90](https://github.com/arcorbis/action-runner-scaler/issues/90)) ([224f54a](https://github.com/arcorbis/action-runner-scaler/commit/224f54ad9aa142265451ce8a727874ea9511a982)), closes [#82](https://github.com/arcorbis/action-runner-scaler/issues/82)
* **runner:** give each class its system label and add the macos class ([#94](https://github.com/arcorbis/action-runner-scaler/issues/94)) ([8ee8278](https://github.com/arcorbis/action-runner-scaler/commit/8ee82787ac64a610bcb69ef9899a58c6e0e30bb2)), closes [#61](https://github.com/arcorbis/action-runner-scaler/issues/61)
* **runner:** label each runner with self-hosted, its system, architecture and size ([#112](https://github.com/arcorbis/action-runner-scaler/issues/112)) ([49f47da](https://github.com/arcorbis/action-runner-scaler/commit/49f47daffd3f348c43d3236d26e54bf4dceb01e1)), closes [#111](https://github.com/arcorbis/action-runner-scaler/issues/111)
* **tart:** run one runner in a disposable macOS VM ([#95](https://github.com/arcorbis/action-runner-scaler/issues/95)) ([9b086f0](https://github.com/arcorbis/action-runner-scaler/commit/9b086f0be10da97a0f595a19565162199252f984)), closes [#62](https://github.com/arcorbis/action-runner-scaler/issues/62)


### Bug Fixes

* **scaler:** remove the runner of a container that exits before its job ([#99](https://github.com/arcorbis/action-runner-scaler/issues/99)) ([ef8d1e7](https://github.com/arcorbis/action-runner-scaler/commit/ef8d1e712cbe0c4f052316d30e78f2fa6ec32a16))
* **scaler:** stop pinning runners to their own CPUs ([#81](https://github.com/arcorbis/action-runner-scaler/issues/81)) ([ed8a37f](https://github.com/arcorbis/action-runner-scaler/commit/ed8a37f5d9f35ec1dd130a5687a22bd88518634b))

## [1.2.0](https://github.com/arcorbis/action-runner-scaler/compare/v1.1.0...v1.2.0) (2026-12-10)


### Features

* **scaler:** pin each runner to its own CPUs ([#78](https://github.com/arcorbis/action-runner-scaler/issues/78)) ([b786bb1](https://github.com/arcorbis/action-runner-scaler/commit/b786bb121e1208add6c491f25c50820cb92e1a07))

## [1.1.0](https://github.com/arcorbis/action-runner-scaler/compare/v1.0.0...v1.1.0) (2026-12-09)


### Features

* **scaler:** fit the size classes and pause a crash-looping class ([#75](https://github.com/arcorbis/action-runner-scaler/issues/75)) ([24a9a97](https://github.com/arcorbis/action-runner-scaler/commit/24a9a972df4b97a29c3a0338b31122d6e7bfe95e))
* **update:** add the update command ([#73](https://github.com/arcorbis/action-runner-scaler/issues/73)) ([a83a9af](https://github.com/arcorbis/action-runner-scaler/commit/a83a9afb67f56688f86efe6237d6d966a86dadb7))

## 1.0.0 (2026-12-04)


### Features

* **bootstrap:** load the token that opens the secrets store ([#8](https://github.com/arcorbis/action-runner-scaler/issues/8)) ([c2afa63](https://github.com/arcorbis/action-runner-scaler/commit/c2afa63090c53c8a9aaa98a447af010bc8c7034c))
* **capacity:** limit the runners of each size class ([#11](https://github.com/arcorbis/action-runner-scaler/issues/11)) ([8499e07](https://github.com/arcorbis/action-runner-scaler/commit/8499e072ecac8e510fe9a0a3f9d147731ce32123))
* **command:** run the scale set of every class of the host ([#35](https://github.com/arcorbis/action-runner-scaler/issues/35)) ([7e0ad40](https://github.com/arcorbis/action-runner-scaler/commit/7e0ad4009df1ecca96021dfb03dbb6b9c16f15ac)), closes [#21](https://github.com/arcorbis/action-runner-scaler/issues/21)
* **config:** pin the runner image by tag and digest ([#38](https://github.com/arcorbis/action-runner-scaler/issues/38)) ([6f9668c](https://github.com/arcorbis/action-runner-scaler/commit/6f9668c213408401f02ebfea51958dca9588bf99)), closes [#37](https://github.com/arcorbis/action-runner-scaler/issues/37)
* **config:** read the configuration file ([#33](https://github.com/arcorbis/action-runner-scaler/issues/33)) ([69c4746](https://github.com/arcorbis/action-runner-scaler/commit/69c47466eba89ac61e6adc5a5a009b0d10166358)), closes [#19](https://github.com/arcorbis/action-runner-scaler/issues/19)
* **github:** create or reuse the scale set of each class ([#34](https://github.com/arcorbis/action-runner-scaler/issues/34)) ([135ad3f](https://github.com/arcorbis/action-runner-scaler/commit/135ad3ff7817d653bffb4ea2d1ee844fdc48a2dc)), closes [#20](https://github.com/arcorbis/action-runner-scaler/issues/20)
* **install:** write the user service unit ([#50](https://github.com/arcorbis/action-runner-scaler/issues/50)) ([64ecc05](https://github.com/arcorbis/action-runner-scaler/commit/64ecc0594256640c2280d532c72040df382332fc)), closes [#24](https://github.com/arcorbis/action-runner-scaler/issues/24)
* **machine:** start the podman machine on demand and stop it when idle ([#28](https://github.com/arcorbis/action-runner-scaler/issues/28)) ([61ab53a](https://github.com/arcorbis/action-runner-scaler/commit/61ab53aab0b9cc548d885b107b783dfea664aebd)), closes [#15](https://github.com/arcorbis/action-runner-scaler/issues/15)
* **podman:** run a runner container with podman ([#26](https://github.com/arcorbis/action-runner-scaler/issues/26)) ([bf203f5](https://github.com/arcorbis/action-runner-scaler/commit/bf203f5c18e1a897bd87ab0b29f661eb0cb0e438)), closes [#14](https://github.com/arcorbis/action-runner-scaler/issues/14)
* **runner:** describe the runner containers ([#5](https://github.com/arcorbis/action-runner-scaler/issues/5)) ([2d9008e](https://github.com/arcorbis/action-runner-scaler/commit/2d9008e0a8d7eddbb1ed64f3c77eed883e133338))
* **runner:** name each runner uniquely ([#6](https://github.com/arcorbis/action-runner-scaler/issues/6)) ([0ebaf41](https://github.com/arcorbis/action-runner-scaler/commit/0ebaf417fadc60183763df86b909da72acf86bde))
* **runner:** size the shared memory of each class ([#54](https://github.com/arcorbis/action-runner-scaler/issues/54)) ([960e4e1](https://github.com/arcorbis/action-runner-scaler/commit/960e4e10241204705056c8776c3387210830eed2)), closes [#52](https://github.com/arcorbis/action-runner-scaler/issues/52)
* **scaler:** adopt the runner containers of a previous run ([#30](https://github.com/arcorbis/action-runner-scaler/issues/30)) ([abddbcd](https://github.com/arcorbis/action-runner-scaler/commit/abddbcd6a8b15c310819f38ee63aa9c183eed1c3)), closes [#16](https://github.com/arcorbis/action-runner-scaler/issues/16)
* **scaler:** start one runner per assigned job ([#12](https://github.com/arcorbis/action-runner-scaler/issues/12)) ([8ab5e19](https://github.com/arcorbis/action-runner-scaler/commit/8ab5e19380c98266be38e539b8e13326d3b39deb))
* **scaler:** stop a runner that receives no job ([#31](https://github.com/arcorbis/action-runner-scaler/issues/31)) ([736b05c](https://github.com/arcorbis/action-runner-scaler/commit/736b05cb5d6f5be8f33f1dd2ad234388726bb5a9)), closes [#17](https://github.com/arcorbis/action-runner-scaler/issues/17)
* **secrets:** read the github app key with the bws command ([#32](https://github.com/arcorbis/action-runner-scaler/issues/32)) ([17bfbdd](https://github.com/arcorbis/action-runner-scaler/commit/17bfbdd800612bc142e848f4cd8160ae1973b366)), closes [#18](https://github.com/arcorbis/action-runner-scaler/issues/18)


### Bug Fixes

* **runner:** allow execution in the work directories ([#29](https://github.com/arcorbis/action-runner-scaler/issues/29)) ([61d66df](https://github.com/arcorbis/action-runner-scaler/commit/61d66dfe7d5238543d252baf629e2be781e953ca))
* **runner:** start the runner process with a writable root ([#53](https://github.com/arcorbis/action-runner-scaler/issues/53)) ([5adb365](https://github.com/arcorbis/action-runner-scaler/commit/5adb365821ea35e4a9b075b0b05bac66570de8cb)), closes [#51](https://github.com/arcorbis/action-runner-scaler/issues/51)
