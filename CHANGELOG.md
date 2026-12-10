# Changelog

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
