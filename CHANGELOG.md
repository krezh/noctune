# Changelog

## Unreleased

### Features

* **web:** derive page titles and favicon from the Discord bot profile
* **player:** persist complete playback history in SQLite with paginated browsing

## [0.5.1](https://github.com/krezh/noctune/compare/0.5.0...0.5.1) (2026-12-28)


### Features

* **youtube:** play or work around age-restricted videos ([994dee8](https://github.com/krezh/noctune/commit/994dee8c7d97dcf3ed3810afad626ffdbf4aea43))


### Bug Fixes

* **deps:** update module github.com/thomas-vilte/dave-go (v0.6.1 ➔ v0.6.2) ([#64](https://github.com/krezh/noctune/issues/64)) ([90fe882](https://github.com/krezh/noctune/commit/90fe882bc738c920a61aaae6b85383187efce3f5))

## [0.5.0](https://github.com/krezh/noctune/compare/0.4.2...0.5.0) (2026-12-24)


### ⚠ BREAKING CHANGES

* **deps:** Update module github.com/disgoorg/disgo (v0.20.1-0.20261220232347-a71649e17d62 ➔ v0.21.0) ([#61](https://github.com/krezh/noctune/issues/61))

### Features

* **deps:** Update module github.com/disgoorg/disgo (v0.20.1-0.20261220232347-a71649e17d62 ➔ v0.21.0) ([#61](https://github.com/krezh/noctune/issues/61)) ([d49914a](https://github.com/krezh/noctune/commit/d49914a50f15da663cb240eb9ed03b0a3e89ec61))


### Bug Fixes

* correct voice, queue, restart and playlist handling ([dc10f6c](https://github.com/krezh/noctune/commit/dc10f6cf976ddfaf6d2074cc821e5cb994888b26))
* **deps:** update github.com/disgoorg/disgo digest (082eb7c ➔ 554c89d) ([#57](https://github.com/krezh/noctune/issues/57)) ([b96fe6d](https://github.com/krezh/noctune/commit/b96fe6da2fb17bcc6f7555119d98072535a3c3aa))
* **deps:** update github.com/disgoorg/disgo digest (1eab7cf ➔ 082eb7c) ([#56](https://github.com/krezh/noctune/issues/56)) ([fb1caf8](https://github.com/krezh/noctune/commit/fb1caf8d4d86937e5eb2067d7bdf3ab9b493ac8a))
* **deps:** update github.com/disgoorg/disgo digest (554c89d ➔ a71649e) ([#60](https://github.com/krezh/noctune/issues/60)) ([3f4026d](https://github.com/krezh/noctune/commit/3f4026d20814c6a024b8070798ff120ff0358583))
* **deps:** update github.com/disgoorg/disgo digest (dd821aa ➔ 1eab7cf) ([#54](https://github.com/krezh/noctune/issues/54)) ([8890203](https://github.com/krezh/noctune/commit/8890203ddbc7bd1ec61dd1b8feb502feb9e3ff10))
* **deps:** update module github.com/thomas-vilte/dave-go (v0.6.0 ➔ v0.6.1) ([#62](https://github.com/krezh/noctune/issues/62)) ([7442389](https://github.com/krezh/noctune/commit/74423893397d235c420aded0b83621e7c2f166dd))
* stop hangs, leaked downloads and access gaps ([3912bc4](https://github.com/krezh/noctune/commit/3912bc416166dd2e814ea3f663022a8f81338f45))


### Code Refactoring

* share voice join, load cancellation and yt-dlp handling ([ec452cc](https://github.com/krezh/noctune/commit/ec452cc2c6947c2dac5159ce719fc745c4f023b7))

## [0.4.2](https://github.com/krezh/noctune/compare/0.4.1...0.4.2) (2026-12-15)


### Bug Fixes

* **voice:** stop dropping large audio packets, which made playback stutter ([959a7c6](https://github.com/krezh/noctune/commit/959a7c6176c0fe9240f800d47772a0a48c33bd64))

## [0.4.1](https://github.com/krezh/noctune/compare/0.4.0...0.4.1) (2026-12-15)


### Bug Fixes

* **audio:** drop the ffmpeg option that stopped every track from playing ([5e11bb7](https://github.com/krezh/noctune/commit/5e11bb7f67441d3234be65785c049163d8d82cce))


### Tests

* **audio:** play a clip through the runtime image's ffmpeg in CI ([d23e673](https://github.com/krezh/noctune/commit/d23e673556402b15314dad87724db56e85ecbae4))

## [0.4.0](https://github.com/krezh/noctune/compare/0.3.9...0.4.0) (2026-12-13)


### ⚠ BREAKING CHANGES

* **deps:** Update module github.com/thomas-vilte/dave-go (v0.5.1 ➔ v0.6.0) ([#48](https://github.com/krezh/noctune/issues/48))

### Features

* **deps:** Update module github.com/thomas-vilte/dave-go (v0.5.1 ➔ v0.6.0) ([#48](https://github.com/krezh/noctune/issues/48)) ([dec2708](https://github.com/krezh/noctune/commit/dec27089548236c772bfeb395da267fd48561f14))


### Bug Fixes

* **deps:** update dependency yt-dlp (2026.12.6 ➔ 2026.12.12) ([#50](https://github.com/krezh/noctune/issues/50)) ([6a5125a](https://github.com/krezh/noctune/commit/6a5125a7ebfa66f57d22fcc8be577f2f78a52b1b))

## [0.3.9](https://github.com/krezh/noctune/compare/0.3.8...0.3.9) (2026-12-06)


### Features

* **deps:** update dependency yt-dlp (2026.11.23 ➔ 2026.12.6) ([#43](https://github.com/krezh/noctune/issues/43)) ([c05e2f2](https://github.com/krezh/noctune/commit/c05e2f2869969355a9a15bc6140eba32e1916c86))

## [0.3.8](https://github.com/krezh/noctune/compare/0.3.7...0.3.8) (2026-12-03)


### Bug Fixes

* **web:** stop history's load-more row from turning into a track row ([6690d98](https://github.com/krezh/noctune/commit/6690d98ae35963d54822607a0a51fa2eb8e091b5))

## [0.3.7](https://github.com/krezh/noctune/compare/0.3.6...0.3.7) (2026-12-03)


### Bug Fixes

* **web:** stop live updates from turning one control into another ([c33ef51](https://github.com/krezh/noctune/commit/c33ef5150e4040a362a3c201fd41be891e9a0645))

## [0.3.6](https://github.com/krezh/noctune/compare/0.3.5...0.3.6) (2026-12-03)


### Bug Fixes

* **player:** rejoin voice instead of skipping the queue when the connection dies ([de08059](https://github.com/krezh/noctune/commit/de08059f47c324c69746184a8de0346c57e1ba8d))
* **web:** morph live updates in place and fix the queue row menu ([6a681d6](https://github.com/krezh/noctune/commit/6a681d6a987b069fff35f28495d70367daff7919))

## [0.3.5](https://github.com/krezh/noctune/compare/0.3.4...0.3.5) (2026-12-01)


### Features

* **web:** move the history day strip onto the day heading line ([d1f1af3](https://github.com/krezh/noctune/commit/d1f1af305500230a9e91c7ab0e9b052560f313a2))

## [0.3.4](https://github.com/krezh/noctune/compare/0.3.3...0.3.4) (2026-12-01)


### Features

* **web:** redesign the guild page with seeking, live listeners and a three-column layout ([8f39934](https://github.com/krezh/noctune/commit/8f399348adfcb34d3e0996aaf166609ccb551558))

## [0.3.3](https://github.com/krezh/noctune/compare/0.3.2...0.3.3) (2026-12-01)


### Features

* **deps:** update dependency yt-dlp (2026.10.26 ➔ 2026.11.23) ([#36](https://github.com/krezh/noctune/issues/36)) ([48e9267](https://github.com/krezh/noctune/commit/48e92675689f320c8eaa57a9d12ef00d51342bf7))
* **deps:** update module modernc.org/sqlite (v1.62.0 ➔ v1.63.0) ([#34](https://github.com/krezh/noctune/issues/34)) ([31af38b](https://github.com/krezh/noctune/commit/31af38bbf410ccb44c28fe632db39be20470dcaf))
* **deps:** update module modernc.org/sqlite (v1.63.0 ➔ v1.64.0) ([#37](https://github.com/krezh/noctune/issues/37)) ([b91ef3c](https://github.com/krezh/noctune/commit/b91ef3c12f640fb59adfb597eefdda6f754ce758))
* **history:** show play times and filter or sort history by day ([e62365e](https://github.com/krezh/noctune/commit/e62365e0f4a71b4993864097cf5abccf839f7740))


### Bug Fixes

* **youtube:** solve YouTube challenges with node so tracks stop failing to load ([16c17d3](https://github.com/krezh/noctune/commit/16c17d31e6dcdb07ba97a44b4aba36ac86025fd7))

## [0.3.2](https://github.com/krezh/noctune/compare/0.3.1...0.3.2) (2026-11-21)


### Bug Fixes

* **web:** rework queue drag-to-reorder ([8ed9aae](https://github.com/krezh/noctune/commit/8ed9aae280c0987b230ecb74cc958ad7c6017085))

## [0.3.1](https://github.com/krezh/noctune/compare/0.3.0...0.3.1) (2026-11-20)


### Features

* **player:** persist queue and playback state across restarts ([7577269](https://github.com/krezh/noctune/commit/7577269cbb53d4900cfe7cb2117c5353d7316987))
* **queue:** fair round-robin queueing and play next ([ca4bbae](https://github.com/krezh/noctune/commit/ca4bbaec66c10912ff5e11b1715bdf0367a0764d))

## [0.3.0](https://github.com/krezh/noctune/compare/0.2.7...0.3.0) (2026-11-09)


### ⚠ BREAKING CHANGES

* **deps:** Update module golang.org/x/oauth2 (v0.37.0 ➔ v0.38.0) ([#31](https://github.com/krezh/noctune/issues/31))
* **deps:** Update module github.com/disgoorg/disgo (v0.19.6 ➔ v0.20.0) ([#28](https://github.com/krezh/noctune/issues/28))

### Features

* **deps:** Update module github.com/disgoorg/disgo (v0.19.6 ➔ v0.20.0) ([#28](https://github.com/krezh/noctune/issues/28)) ([89a3307](https://github.com/krezh/noctune/commit/89a3307a63355c866cd41f76ba2e0be8df94a829))
* **deps:** Update module golang.org/x/oauth2 (v0.37.0 ➔ v0.38.0) ([#31](https://github.com/krezh/noctune/issues/31)) ([fc27af5](https://github.com/krezh/noctune/commit/fc27af5ab145b08a9dd1c3a15b43352a641d1bb7))
* **deps:** update module modernc.org/sqlite (v1.61.1 ➔ v1.62.0) ([#30](https://github.com/krezh/noctune/issues/30)) ([157e6dc](https://github.com/krezh/noctune/commit/157e6dc295292e25d20d37dcb61f780ba57af8d9))

## [0.2.7](https://github.com/krezh/noctune/compare/0.2.6...0.2.7) (2026-11-03)


### Bug Fixes

* **deps:** update dependency yt-dlp (2026.10.21 ➔ 2026.10.26) ([#23](https://github.com/krezh/noctune/issues/23)) ([c04c285](https://github.com/krezh/noctune/commit/c04c28575d5edb701b475df8199b7a56f4864d78))
* **deps:** update module github.com/caarlos0/env/v11 (v11.4.1 ➔ v11.4.2) ([#26](https://github.com/krezh/noctune/issues/26)) ([feeb05e](https://github.com/krezh/noctune/commit/feeb05e0e259851192b89bc3f99cc341b90ac478))
* **deps:** update module modernc.org/sqlite (v1.61.0 ➔ v1.61.1) ([#25](https://github.com/krezh/noctune/issues/25)) ([c02a4b5](https://github.com/krezh/noctune/commit/c02a4b5dd1fa0ff73cddd9654081dd0349da3929))

## [0.2.6](https://github.com/krezh/noctune/compare/0.2.5...0.2.6) (2026-10-23)


### Features

* **player:** persist playback history in sqlite ([ca90ab9](https://github.com/krezh/noctune/commit/ca90ab939f8c44ae07f7c85b85eaa310ef05c5be))

## [0.2.5](https://github.com/krezh/noctune/compare/0.2.4...0.2.5) (2026-10-23)


### Features

* **audio:** normalize playback loudness ([a23d09b](https://github.com/krezh/noctune/commit/a23d09b1847451d7fdbd9e71f8a3bec251e30466))
* **deps:** update dependency yt-dlp (2026.8.19 ➔ 2026.10.21) ([#19](https://github.com/krezh/noctune/issues/19)) ([b72ddc2](https://github.com/krezh/noctune/commit/b72ddc2da68a421de700dff730e1b1d8f58f608b))

## [0.2.4](https://github.com/krezh/noctune/compare/0.2.3...0.2.4) (2026-10-18)


### Bug Fixes

* mobile view improvements ([7e112b9](https://github.com/krezh/noctune/commit/7e112b9834345d530f3f8faf9138f181ca814836))

## [0.2.3](https://github.com/krezh/noctune/compare/0.2.2...0.2.3) (2026-10-18)


### Bug Fixes

* **api:** bound queues and release cached state ([bbd3889](https://github.com/krezh/noctune/commit/bbd3889ab54e5700445a333837d9dd11bddb0f1f))
* **audio:** preserve mute and honor ffmpeg path ([e75dc06](https://github.com/krezh/noctune/commit/e75dc0637ed7f9d056b6f3d2ad317933831460bf))
* **bot:** enforce voice ownership and coordinate status ([b2515c6](https://github.com/krezh/noctune/commit/b2515c6cee43c2ae8104f6a8f9b671d33173537d))
* **ci:** run lint checks in devenv test ([66165f6](https://github.com/krezh/noctune/commit/66165f6f9796e0e93d93c729aac0a091c21eff25))
* **config:** wire runtime limits and log level ([98e5c81](https://github.com/krezh/noctune/commit/98e5c81c1455b165ac7b78bf71af07e782e68cc9))
* **player:** make manager shutdown exhaustive ([edd307b](https://github.com/krezh/noctune/commit/edd307b65c1eb6fa888e0e4dd424909ceef27823))
* **player:** preserve queued tracks until voice joins ([175541b](https://github.com/krezh/noctune/commit/175541bc8a65ea0a50c3afd83895da61bc764d4c))
* **web:** default to user's active voice server ([627dc7d](https://github.com/krezh/noctune/commit/627dc7dee5ae587dcbf42d9b46abf9844c7f61b6))
* **youtube:** bound subprocesses and audio cache ([bc6cd57](https://github.com/krezh/noctune/commit/bc6cd57833e5aaff8c6807619cc77ab75310b630))


### Miscellaneous Chores

* **devenv:** update locked inputs ([4c7cfd8](https://github.com/krezh/noctune/commit/4c7cfd8ac0b60ca999eb60f1905d20217add08b7))

## [0.2.2](https://github.com/krezh/noctune/compare/0.2.1...0.2.2) (2026-10-05)


### Features

* **web:** derive branding from bot profile ([db437fa](https://github.com/krezh/noctune/commit/db437fa63444e453fe6b93e5d9a1c2717b4de168))

## [0.2.1](https://github.com/krezh/noctune/compare/0.2.0...0.2.1) (2026-09-30)


### Features

* **queue:** show track links and resolve youtube 403 stream errors ([9168583](https://github.com/krezh/noctune/commit/91685830857f057c5daa355c69e86db34379bcc6))


### Tests

* **youtube:** replace live network test with hermetic argument test ([8f45be7](https://github.com/krezh/noctune/commit/8f45be74aadc1daa85eb4d37c71465d0e67db989))

## [0.2.0](https://github.com/krezh/noctune/compare/0.1.5...0.2.0) (2026-09-08)


### ⚠ BREAKING CHANGES

* **deps:** Update module golang.org/x/oauth2 (v0.36.0 ➔ v0.37.0) ([#10](https://github.com/krezh/noctune/issues/10))

### Features

* **deps:** Update module golang.org/x/oauth2 (v0.36.0 ➔ v0.37.0) ([#10](https://github.com/krezh/noctune/issues/10)) ([dcf34d3](https://github.com/krezh/noctune/commit/dcf34d33db845ebe7834b6ba19fd53b5e9412b91))

## [0.1.5](https://github.com/krezh/noctune/compare/0.1.4...0.1.5) (2026-08-25)


### Features

* **api:** add graceful search worker shutdown ([9ac00eb](https://github.com/krezh/noctune/commit/9ac00eb8fa0a7c3fbb43454176d418cbfb0de9ec))
* **bot:** add graceful watcher shutdown ([14de10d](https://github.com/krezh/noctune/commit/14de10dc1bf144d35d75169351a8095a1c99f6e2))
* **player:** add graceful manager shutdown ([2d5b1a0](https://github.com/krezh/noctune/commit/2d5b1a07a765b4746ce3c90520e6ea94af617ca6))


### Bug Fixes

* **api:** close unauthorized SSE streams ([95cd7c4](https://github.com/krezh/noctune/commit/95cd7c4af078a23fa2e6f8d6f81d77a1ffc332f8))
* **api:** enforce same-origin mutations ([96fd27d](https://github.com/krezh/noctune/commit/96fd27d15ad623f5fa8a05faf0c0269f84bc7c91))
* **app:** coordinate graceful shutdown ([66d8eea](https://github.com/krezh/noctune/commit/66d8eea0428f9450cf8fcd35ae99db8ea7a8774a))
* **audio:** drain buffered frames before completion ([5083b6c](https://github.com/krezh/noctune/commit/5083b6c44d962ca95c11b88fa78cfb5ed76082eb))
* **audio:** make playback stop idempotent ([f1e554e](https://github.com/krezh/noctune/commit/f1e554edba0bec6a91bad4809d3fc4f46bb9b930))
* **audio:** propagate encoder and source failures ([b1eb890](https://github.com/krezh/noctune/commit/b1eb890b8507db7ec5f9d040f66c43384c988f37))
* **audio:** signal completion after cleanup ([ea30205](https://github.com/krezh/noctune/commit/ea3020534711cfc79559b2a8da39011e5e1ea01f))
* **auth:** preserve sessions across restarts ([9df9a24](https://github.com/krezh/noctune/commit/9df9a2447451fb1856be483fd7fe1325afc230af))
* **auth:** revoke logged-out sessions ([ab8b6c0](https://github.com/krezh/noctune/commit/ab8b6c0336359f5d245bf5d7f170bc45fd294bec))
* **config:** reject partial Discord OAuth credentials ([692863f](https://github.com/krezh/noctune/commit/692863f593b3d2a76e2b82adb8aad616665ccea0))
* **player:** cancel invalidated track resolution ([e78c40c](https://github.com/krezh/noctune/commit/e78c40c0f5f42e77263d191fc4b5f49e0881f3e3))
* **player:** cancel invalidated track startup ([a1b9af4](https://github.com/krezh/noctune/commit/a1b9af437ae73aedb5ca252923094aba4030411e))
* **player:** reject joins during shutdown ([d144715](https://github.com/krezh/noctune/commit/d1447156d5463be985238f73b4954c7ddbfa0b3f))
* **player:** reject stale playback transitions ([4b49da8](https://github.com/krezh/noctune/commit/4b49da8ac5906eff05e844f66baec625e0585121))
* **player:** serialize voice connection transitions ([4d35b83](https://github.com/krezh/noctune/commit/4d35b8304777418fce8db3e63f7edc9ef5979396))
* **server:** bound HTTP connection lifetimes ([3de9c4a](https://github.com/krezh/noctune/commit/3de9c4ab90b7421ae8e4959b51d6b52775c0ae71))
* **ui:** show complete loop button hover border ([6c85265](https://github.com/krezh/noctune/commit/6c8526559b3b4edca39696f47ddeab7011564d08))


### Tests

* cover lifecycle and playback invariants ([9f676a4](https://github.com/krezh/noctune/commit/9f676a453663c01d835b78d06de7d9fd0b5c9ed2))

## [0.1.4](https://github.com/krezh/noctune/compare/0.1.3...0.1.4) (2026-08-23)


### Bug Fixes

* **bot:** run voice channel status update async to unblock presence updates ([2b0d54e](https://github.com/krezh/noctune/commit/2b0d54e4ef48fd2a88d108918f4b8e790e631563))
* **web:** double player max-width from 640px to 1280px ([dd23abb](https://github.com/krezh/noctune/commit/dd23abbfdfa9cbd57582671f428e0f8b349a86d9))

## [0.1.3](https://github.com/krezh/noctune/compare/0.1.2...0.1.3) (2026-08-23)


### Features

* **player:** stream playlist tracks into queue as they resolve ([ece7737](https://github.com/krezh/noctune/commit/ece773752a39dbe3b7cd89082bb9660f76c224ca))


### Bug Fixes

* **player:** gofmt alignment after adding loadingPlaylist field ([9fa6ee1](https://github.com/krezh/noctune/commit/9fa6ee19587c2c19dc7e1b4509e44f9d4a18d6dc))

## [0.1.2](https://github.com/krezh/noctune/compare/0.1.1...0.1.2) (2026-08-23)


### Features

* **bot:** show now-playing in bot status and voice channel status ([bb2f267](https://github.com/krezh/noctune/commit/bb2f267def905c6ebe22745e35ccc60cb94cdc1a))
* **bot:** use Discord embeds for rich bot replies ([c72827b](https://github.com/krezh/noctune/commit/c72827b4144105e4cde9ee6d48e463afe2e0812a))
* **container:** update image golang (1.26 ➔ 1.27) ([#5](https://github.com/krezh/noctune/issues/5)) ([fa508a3](https://github.com/krezh/noctune/commit/fa508a3d838d5627e1991cc15738f2c1f752316f))


### Bug Fixes

* **audio:** fix stop latency, add starvation tracking and buffer logging ([e8d266a](https://github.com/krezh/noctune/commit/e8d266a28cdf2e9e32a968ddca7454199fee126c))
* **bot:** fix voice join deadlock and context propagation ([ded4b33](https://github.com/krezh/noctune/commit/ded4b33a16d3d494576bb41a9934f54990aa704e))

## [0.1.1](https://github.com/krezh/noctune/compare/0.1.0...0.1.1) (2026-08-22)


### Features

* Initial commit ([94d2b21](https://github.com/krezh/noctune/commit/94d2b217987d238b37380f31b6c03ccb3c685a6e))
* **web:** add live YouTube search autocomplete to queue search box ([5172554](https://github.com/krezh/noctune/commit/51725548bc7ab553a0b3c9ee3d633fc8c68be047))
