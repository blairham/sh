# Changelog

All notable changes to sh are recorded here by
[release-please](https://github.com/googleapis/release-please), from the
Conventional Commit title of each squash-merged pull request — see
`AGENTS.md`, *Pull request titles*. Do not edit it by hand: release-please
writes each version's section in its release pull request, and that section
is the release's notes on GitHub. The release workflow fails a tag that has
none.

Pre-stable releases (`v0.x.y`) make no compatibility promise. Until `v1.0.0`,
`feat` and `fix` both bump the patch version and a breaking change bumps the
minor.

## [0.0.43](https://github.com/blairham/sh/compare/v0.0.42...v0.0.43) (2026-12-24)


### Added

* **release:** host the homebrew bottles on GitHub Packages ([#7583](https://github.com/blairham/sh/issues/7583)) ([51fd43b](https://github.com/blairham/sh/commit/51fd43b936e9414d2957e69d292cb269b4a7f31a))
* **syntax/interp:** read ksh93's &lt;&gt;; redirection ([#7500](https://github.com/blairham/sh/issues/7500)) ([51e69dd](https://github.com/blairham/sh/commit/51e69dd2588cff08b8090bc334f0e54025ebce14))


### Fixed

* **dialect/zsh:** tail parentheses answer the shell's own pid in $sysparams[pid] ([#7521](https://github.com/blairham/sh/issues/7521)) ([4b8d5d4](https://github.com/blairham/sh/commit/4b8d5d473bdf8d37e3fd7126ffb9007c40f4ecb4))
* **interp:** -v on a scalar evaluates its subscript; bash and ksh read element 0 ([#7542](https://github.com/blairham/sh/issues/7542)) ([b9eeccc](https://github.com/blairham/sh/commit/b9eeccc6fa314cedfb0f94a0b8aa2665297c4151))
* **interp/ash:** leave a sourced file's operands for the EXIT trap after an exit in it ([#7466](https://github.com/blairham/sh/issues/7466)) ([08a1626](https://github.com/blairham/sh/commit/08a16267eb01210a85b91442ca3b18a340e52768))
* **interp/bash/ksh/zsh:** answer ${a[@]:=x} on a name that is not a table ([#7550](https://github.com/blairham/sh/issues/7550)) ([0561730](https://github.com/blairham/sh/commit/05617306f7a999c3d97687f89670c6204b277204))
* **interp/bash:** a ( … ) pipeline element's death under the monitor is the element's ([#7577](https://github.com/blairham/sh/issues/7577)) ([5df1bf8](https://github.com/blairham/sh/commit/5df1bf8f9133527e26fe051f61f7297ccb53f3da))
* **interp/bash:** answer the shell's own kill after the ! that negates it ([#7533](https://github.com/blairham/sh/issues/7533)) ([4904dcf](https://github.com/blairham/sh/commit/4904dcfae19c8d324fc4300f58488914b5860b88))
* **interp/bash:** end only the loop when a for loop's name is readonly ([#7553](https://github.com/blairham/sh/issues/7553)) ([0ede702](https://github.com/blairham/sh/commit/0ede7025556a379de4047d52da18c590ab5bca30))
* **interp/bash:** exec hands on only the _ its own prefix writes ([#7538](https://github.com/blairham/sh/issues/7538)) ([b61e638](https://github.com/blairham/sh/commit/b61e6388a0fce6a91e91dafaeb1b16be5ff04a9f))
* **interp/bash:** hold an outside INT for the whole of a ( … ) body ([#7536](https://github.com/blairham/sh/issues/7536)) ([27dd72b](https://github.com/blairham/sh/commit/27dd72b543b04964af3c12c2f4ba1f586c6e4414))
* **interp/bash:** name the program a pipeline element ran in its killed notice ([#7576](https://github.com/blairham/sh/issues/7576)) ([4d184fa](https://github.com/blairham/sh/commit/4d184fa1fab178977cb0fff09faf3a9b97cd9755))
* **interp/bash:** report a reference's bad target before the freeze ([#7558](https://github.com/blairham/sh/issues/7558)) ([9b6f629](https://github.com/blairham/sh/commit/9b6f62941761b96853f1bc7393eb886bd124abb4))
* **interp/bash:** settle a refused expansion store at a pipeline element and a job ([#7545](https://github.com/blairham/sh/issues/7545)) ([0ed2581](https://github.com/blairham/sh/commit/0ed2581d7f36079c1330b09eb724b4f05ee12b8c))
* **interp/bash:** store ${!r:=word} on the name r holds ([#7551](https://github.com/blairham/sh/issues/7551)) ([3c56989](https://github.com/blairham/sh/commit/3c569897547a6f6dc1a99eea72f5fa634c16ed4c))
* **interp/bash:** wait out a command substitution before dying of an outside INT ([#7457](https://github.com/blairham/sh/issues/7457)) ([8f058c5](https://github.com/blairham/sh/commit/8f058c5441786816da9f330adfb9aad17e197956)), closes [#7090](https://github.com/blairham/sh/issues/7090)
* **interp/dash:** an exit trap inside a call sees the script's parameters ([#7539](https://github.com/blairham/sh/issues/7539)) ([6ae7087](https://github.com/blairham/sh/commit/6ae7087635e8a38ef94123f155f95e2527036733))
* **interp/dash:** report a command substitution a group kill ends ([#7574](https://github.com/blairham/sh/issues/7574)) ([105a673](https://github.com/blairham/sh/commit/105a673afd6b07f69e653259ff5ad641236ac4c9))
* **interp/ksh/dash:** keep wait quiet for a death a program's reap saw ([#7504](https://github.com/blairham/sh/issues/7504)) ([3a820f3](https://github.com/blairham/sh/commit/3a820f3f51efc713440bb62a2073c99cc900650b))
* **interp/ksh:** a declaration in an unforked subshell leaves an empty local in the call ([#7441](https://github.com/blairham/sh/issues/7441)) ([aa250f1](https://github.com/blairham/sh/commit/aa250f133b4817cf38f0a2ca9f381b43e732b443))
* **interp/ksh:** a later pipeline element reads a zero $? ([#7509](https://github.com/blairham/sh/issues/7509)) ([5cbef98](https://github.com/blairham/sh/commit/5cbef988e81afe29407b126542825b9522926e07))
* **interp/ksh:** a name() function job's last program is not the job ([#7535](https://github.com/blairham/sh/issues/7535)) ([8c07f39](https://github.com/blairham/sh/commit/8c07f3982e12c1635d5e1da0cb9b81f7412e46c7))
* **interp/ksh:** a prefix to a keyword call is a fresh cell over a readonly name ([#7445](https://github.com/blairham/sh/issues/7445)) ([73dd45d](https://github.com/blairham/sh/commit/73dd45da0b4d05537b7632c2b686db35fb1a5fd4))
* **interp/ksh:** a subscripted prefix entry through a reference is seen behind it ([#7593](https://github.com/blairham/sh/issues/7593)) ([6b673c9](https://github.com/blairham/sh/commit/6b673c9d857467452dc33815d752b88519948585))
* **interp/ksh:** a trap set inside a subshell has the shell catching the signal ([#7515](https://github.com/blairham/sh/issues/7515)) ([c946f48](https://github.com/blairham/sh/commit/c946f48a9ccc3deb74762f5474cdf2860b7a84cb))
* **interp/ksh:** a trim led by a searching ~(…) flavor removes a span ([#7571](https://github.com/blairham/sh/issues/7571)) ([1b4be0e](https://github.com/blairham/sh/commit/1b4be0e7b81f5fa6ce35706d3496c5141f07c977))
* **interp/ksh:** a whole-array subscript in -v is arithmetic, and @ is an error ([#7543](https://github.com/blairham/sh/issues/7543)) ([9f41bb7](https://github.com/blairham/sh/commit/9f41bb7538d7a7d0aaa1d4226e57321c4d73fe55))
* **interp/ksh:** an INT ends the keyword calls whose caller handles it ([#7514](https://github.com/blairham/sh/issues/7514)) ([75a4995](https://github.com/blairham/sh/commit/75a49958e083558a286630fd575faf58ebe0240f))
* **interp/ksh:** die of the signal a 256+N status at the end stands for ([#7568](https://github.com/blairham/sh/issues/7568)) ([a4d3702](https://github.com/blairham/sh/commit/a4d3702f480c78f550617c46273bbe3e5faa85ca))
* **interp/ksh:** end the shell by signal N on exit 256+N ([#7469](https://github.com/blairham/sh/issues/7469)) ([ad4499e](https://github.com/blairham/sh/commit/ad4499e466ad71d2fb11161e73c3ed9bd1d74b28))
* **interp/ksh:** exec a background body's last program past its own handler ([#7567](https://github.com/blairham/sh/issues/7567)) ([23822de](https://github.com/blairham/sh/commit/23822ded02af4fe8bfad1ad6a62d2cfe264a6f25))
* **interp/ksh:** give back what a short read -N took at the end ([#7501](https://github.com/blairham/sh/issues/7501)) ([8f9bf14](https://github.com/blairham/sh/commit/8f9bf14dba333191ec5bcb503082b385ec0aa882))
* **interp/ksh:** keep a status of 256+N whole inside the shell ([#7541](https://github.com/blairham/sh/issues/7541)) ([9dc6e2f](https://github.com/blairham/sh/commit/9dc6e2f4fd72668ee987db1044c1c1ae679f2b4e))
* **interp/ksh:** leave a frozen operand the utility reads to the utility ([#7496](https://github.com/blairham/sh/issues/7496)) ([9ab8f31](https://github.com/blairham/sh/commit/9ab8f31cf98e00ec183fdbaf5153019a6d3f3958))
* **interp/ksh:** let a prefix that becomes a declaration's local over a readonly name land ([#7495](https://github.com/blairham/sh/issues/7495)) ([4e52277](https://github.com/blairham/sh/commit/4e5227729d3b41ff611d8abef24ef6cce501daa7))
* **interp/ksh:** let command take a frozen operand the utility reads ([#7555](https://github.com/blairham/sh/issues/7555)) ([21de057](https://github.com/blairham/sh/commit/21de05707cce521705561b5fcb8d814441505a44))
* **interp/ksh:** locate builtin's complaints at the shell inside a keyword function ([#7446](https://github.com/blairham/sh/issues/7446)) ([cceb544](https://github.com/blairham/sh/commit/cceb54441e770d75fc62f491ed9208845c7a444d)), closes [#7013](https://github.com/blairham/sh/issues/7013)
* **interp/ksh:** parentheses ending a pipeline end as killed by a held INT ([#7511](https://github.com/blairham/sh/issues/7511)) ([9d01c24](https://github.com/blairham/sh/commit/9d01c24dd7397758427312a662ad13358cd27407))
* **interp/ksh:** read -A into an element through a reference ([#7449](https://github.com/blairham/sh/issues/7449)) ([21a8919](https://github.com/blairham/sh/commit/21a89194aaf5653f79e0cc2fed398950426c9765)), closes [#6993](https://github.com/blairham/sh/issues/6993)
* **interp/ksh:** refuse a prefix subscript before the front where the walk reads it ([#7447](https://github.com/blairham/sh/issues/7447)) ([8866ef7](https://github.com/blairham/sh/commit/8866ef77afc24f675f2997925d753de661602b3c)), closes [#6990](https://github.com/blairham/sh/issues/6990)
* **interp/ksh:** run the EXIT trap a keyword call holds on an outside INT ([#7570](https://github.com/blairham/sh/issues/7570)) ([8c63074](https://github.com/blairham/sh/commit/8c630749821207660d3cccbf86c70bcaecbd3b62))
* **interp/ksh:** show a self-sent INT's death status to the EXIT trap ([#7471](https://github.com/blairham/sh/issues/7471)) ([30609d2](https://github.com/blairham/sh/commit/30609d2bd540892724fbf4f5e21c545c779da53b))
* **interp/ksh:** store ${a[0]=x} as a scalar when the name holds no array ([#7499](https://github.com/blairham/sh/issues/7499)) ([d69f9e2](https://github.com/blairham/sh/commit/d69f9e2b05b334dde57012e9aea763ea8ccc53a4))
* **interp/ksh:** trace a keyword call's prefix over a frozen name ([#7561](https://github.com/blairham/sh/issues/7561)) ([5aefa6d](https://github.com/blairham/sh/commit/5aefa6d9612dbfee74edbdc9354d34a92f938195))
* **interp/ksh:** warn on an operator that reaches a present empty key ([#7498](https://github.com/blairham/sh/issues/7498)) ([d830e2a](https://github.com/blairham/sh/commit/d830e2af95317ecfec46020956e0e035366c795d))
* **interp/ksh:** yield the resolved subscript in ${!a[sub]} ([#7563](https://github.com/blairham/sh/issues/7563)) ([04ba92b](https://github.com/blairham/sh/commit/04ba92bd6bf21ff0e1a43f40dbf592754d8761f2))
* **interp/zsh:** a forked simple command runs no EXIT trap set inside it ([#7532](https://github.com/blairham/sh/issues/7532)) ([a82e5a8](https://github.com/blairham/sh/commit/a82e5a8b4020a58f3624af75da3c34507dc0f65c))
* **interp/zsh:** a read of a position too wide warns, quoting the word as written ([#7444](https://github.com/blairham/sh/issues/7444)) ([5ec14b7](https://github.com/blairham/sh/commit/5ec14b7a1a9c058ae8a4f82a00e795aff5745ef7))
* **interp/zsh:** a start-anchored searching suffix trim takes the longest match ([#7518](https://github.com/blairham/sh/issues/7518)) ([e93945a](https://github.com/blairham/sh/commit/e93945a9b652e9e53b84c28ad319943c3dc433fb))
* **interp/zsh:** a traced program's prefix expands in its child ([#7589](https://github.com/blairham/sh/issues/7589)) ([31cf28d](https://github.com/blairham/sh/commit/31cf28dfb7e402eedb2b6e4a4493f8f34a1f57ff))
* **interp/zsh:** an @( ) group takes the written arm under kshglob ([#7520](https://github.com/blairham/sh/issues/7520)) ([a8ee649](https://github.com/blairham/sh/commit/a8ee649b36d10f658a9b6a8a53bd1e9365267542))
* **interp/zsh:** an unknown modifier over an empty array is refused ([#7544](https://github.com/blairham/sh/issues/7544)) ([7d85b8f](https://github.com/blairham/sh/commit/7d85b8f19cb613022ac553a8d673ac9796c04968))
* **interp/zsh:** give a subshell's children the default for an inherited ignore ([#7452](https://github.com/blairham/sh/issues/7452)) ([7064875](https://github.com/blairham/sh/commit/70648752129fcbf925018e723478bb4309d09ba8)), closes [#7088](https://github.com/blairham/sh/issues/7088)
* **interp/zsh:** hand the shell's ignore on from a pipeline element ([#7506](https://github.com/blairham/sh/issues/7506)) ([77ec591](https://github.com/blairham/sh/commit/77ec591692a3a7896ffc2fd515dfaca297fe9c2c))
* **interp/zsh:** let [[ ]] finish over a name set -u refuses ([#7470](https://github.com/blairham/sh/issues/7470)) ([6d9db7b](https://github.com/blairham/sh/commit/6d9db7b485b6a385c117fb93d70c7aad938923cd))
* **interp/zsh:** list a background job's own INT and QUIT ignores ([#7565](https://github.com/blairham/sh/issues/7565)) ([e385486](https://github.com/blairham/sh/commit/e3854866fdf3a6377b4fb6463876bfeda4d9451f))
* **interp/zsh:** make -regex-match wait for zsh/regex, which =~ loads ([#7467](https://github.com/blairham/sh/issues/7467)) ([c9fbea2](https://github.com/blairham/sh/commit/c9fbea27c35414049852643b43eafbd407a10ba7))
* **interp/zsh:** run a handled SIGPIPE twice at a builtin's failed write ([#7530](https://github.com/blairham/sh/issues/7530)) ([5319a7b](https://github.com/blairham/sh/commit/5319a7bab9d55242d32d59c5a3918cbfbb9ee756))
* **interp/zsh:** run no zshexit hook when set -e ends the shell ([#7451](https://github.com/blairham/sh/issues/7451)) ([6ee3b11](https://github.com/blairham/sh/commit/6ee3b11b38b89f59ab690c3e0169040df56832eb)), closes [#7084](https://github.com/blairham/sh/issues/7084)
* **interp/zsh:** run the word behind command -- even when it looks like an option ([#7461](https://github.com/blairham/sh/issues/7461)) ([b318acd](https://github.com/blairham/sh/commit/b318acd366b61f34de94bce7cf16fa27ff859a73)), closes [#7122](https://github.com/blairham/sh/issues/7122)
* **interp/zsh:** say only the builtin's sentence for print -u past the limit ([#7502](https://github.com/blairham/sh/issues/7502)) ([b5365f0](https://github.com/blairham/sh/commit/b5365f0c2fd24cfdade35a370b44d79d9902cd5c))
* **interp/zsh:** trace a program under the name ARGV0 gives it ([#7460](https://github.com/blairham/sh/issues/7460)) ([e50fd59](https://github.com/blairham/sh/commit/e50fd59255bd257441219ffd9a9a14f29b021406)), closes [#7120](https://github.com/blairham/sh/issues/7120)
* **interp/zsh:** warn_nested_var names the key an arithmetic element write uses ([#7440](https://github.com/blairham/sh/issues/7440)) ([f09157e](https://github.com/blairham/sh/commit/f09157e80332d8b84806992f64f24b0f13965c91))
* **interp/zsh:** write a character that does not print in a visible form ([#7443](https://github.com/blairham/sh/issues/7443)) ([d2852a3](https://github.com/blairham/sh/commit/d2852a3cd592a39725963653dcf336a0baae04a8))
* **interp:** a ( … ) as a later pipeline element leads no group under set -m ([#7528](https://github.com/blairham/sh/issues/7528)) ([3d6378e](https://github.com/blairham/sh/commit/3d6378eb344a7c25677ee572228fd191533861f3))
* **interp:** a background job's kill of the shell is a signal from outside ([#7439](https://github.com/blairham/sh/issues/7439)) ([e6b560c](https://github.com/blairham/sh/commit/e6b560ccbba8fbba98a9807e1026845bde695db0))
* **interp:** a command substitution waits for the jobs still holding its output ([#7435](https://github.com/blairham/sh/issues/7435)) ([412e4e7](https://github.com/blairham/sh/commit/412e4e7a8c6f7ba883de5d8d183c7fdd65ef95d1))
* **interp:** a group kill reaches the innermost job a body's set -m made ([#7526](https://github.com/blairham/sh/issues/7526)) ([14aaa84](https://github.com/blairham/sh/commit/14aaa84ca6623cc435ed0f7ff861cab89058aa82))
* **interp:** count a quoted subscript's quoting for the word in ksh ([#7490](https://github.com/blairham/sh/issues/7490)) ([ec74b2e](https://github.com/blairham/sh/commit/ec74b2e92e78a7b0d0d2297e60e1d858e5ae994e))
* **interp:** exec a background body's program past an ignore it set itself ([#7508](https://github.com/blairham/sh/issues/7508)) ([c651321](https://github.com/blairham/sh/commit/c651321eef4ff306dff5d811ef8d723c19482bd7))
* **interp:** give + behind a yielded name its word, and refuse an unset one under set -u ([#7492](https://github.com/blairham/sh/issues/7492)) ([328be66](https://github.com/blairham/sh/commit/328be6656ff1ad56d8a59dd988c9ac4f57edbf56))
* **interp:** give up a refused ${a:=x} store at 2 where bash settles it ([#7482](https://github.com/blairham/sh/issues/7482)) ([115355b](https://github.com/blairham/sh/commit/115355b2c67a0daaf9210fc397894e6eff5a67a4))
* **interp:** hand a program its own path as `_` in bash, zsh and ksh ([#7462](https://github.com/blairham/sh/issues/7462)) ([27f1de1](https://github.com/blairham/sh/commit/27f1de140c91b2097ec172a45cedf7b54ad82e05))
* **interp:** judge a failing return under set -e in the frame it leaves ([#7450](https://github.com/blairham/sh/issues/7450)) ([30251a3](https://github.com/blairham/sh/commit/30251a3e978a187cf3f646f97c681356dcb2403e)), closes [#7083](https://github.com/blairham/sh/issues/7083)
* **interp:** number a substitution body without its command's line continuations ([#7459](https://github.com/blairham/sh/issues/7459)) ([1e1720b](https://github.com/blairham/sh/commit/1e1720be21166f2491419e9fd6b8a9a321d9ed5a))
* **interp:** number a substitution's trap body from where the substitution was written ([#7493](https://github.com/blairham/sh/issues/7493)) ([3e4d40b](https://github.com/blairham/sh/commit/3e4d40b912573c07123dcb92ade1d0e0815bd974))
* **interp:** number a trap body from its own first line when it fires inside eval text ([#7464](https://github.com/blairham/sh/issues/7464)) ([e87d44d](https://github.com/blairham/sh/commit/e87d44d434c36c638c1b204cb7a948f2c308531b))
* **interp:** read the subscript of a -v on an absent name in bash and ksh ([#7475](https://github.com/blairham/sh/issues/7475)) ([d97fd76](https://github.com/blairham/sh/commit/d97fd769be1c90e15b12a8ea0ab96cd74c2d91e6))
* **interp:** refuse a reference over any frozen name, not only a frozen reference ([#7487](https://github.com/blairham/sh/issues/7487)) ([5bfc0a2](https://github.com/blairham/sh/commit/5bfc0a228ff3acf0ef910ce571026b43d0d40773))
* **interp:** refuse a subscripted reference name as the array's in ksh ([#7488](https://github.com/blairham/sh/issues/7488)) ([5bc26cc](https://github.com/blairham/sh/commit/5bc26cc8975cf6947997b65f94ee8918eff1e5b7))
* **interp:** report a pipeline element that a group kill ends ([#7525](https://github.com/blairham/sh/issues/7525)) ([b5afe44](https://github.com/blairham/sh/commit/b5afe44fb743a0869bf51ac62f5423b19dadbc95))
* **interp:** report a program a job's body ran as a child when a signal kills it ([#7438](https://github.com/blairham/sh/issues/7438)) ([40b075e](https://github.com/blairham/sh/commit/40b075ead72af32e9d5f329b11752dfba7900499))
* **interp:** run the arithmetic of a pair subscript on an absent name ([#7472](https://github.com/blairham/sh/issues/7472)) ([a260fb0](https://github.com/blairham/sh/commit/a260fb0d63a4ea63cc5863e71d358baebe5c9ff1))
* **interp:** skip an absent length's subscript and an empty slice's operands in bash ([#7476](https://github.com/blairham/sh/issues/7476)) ([b7241aa](https://github.com/blairham/sh/commit/b7241aae8229158a2e40eed551b2243f14f1bffd))
* **interp:** start a subscripted operand's local fresh in a ksh function body ([#7489](https://github.com/blairham/sh/issues/7489)) ([b748069](https://github.com/blairham/sh/commit/b7480693e706bbf3b80452488a0b1bc405014005))
* **interp:** take a declaration's append operand the utility reads itself in ksh ([#7483](https://github.com/blairham/sh/issues/7483)) ([a85b783](https://github.com/blairham/sh/commit/a85b783fa6c6113276e99c2133f6fcaae69aa0a2))


### Performance

* **interp:** an `integer` line of plain names takes the plain line ([#7587](https://github.com/blairham/sh/issues/7587)) ([a3084c7](https://github.com/blairham/sh/commit/a3084c7f1878451d9a3289c00d72cd59b3293da6))
* **interp:** integer declarations take the empty-shadow route ([#7586](https://github.com/blairham/sh/issues/7586)) ([bc57a77](https://github.com/blairham/sh/commit/bc57a775d0a39f93c283f032b70547731287e608))
* **interp:** prune ksh trims with the reach analysis unless the pattern holds a tilde ([#7517](https://github.com/blairham/sh/issues/7517)) ([66739ae](https://github.com/blairham/sh/commit/66739aeb9a391d0fa6241e23873ba1ce9a8d6235))

## [0.0.42](https://github.com/blairham/sh/compare/v0.0.41...v0.0.42) (2026-11-23)


### Fixed

* **driver:** end the shell on an untrapped XFSZ or PROF from outside, and run a trapped PROF or PIPE on darwin ([#7421](https://github.com/blairham/sh/issues/7421)) ([a03d8a0](https://github.com/blairham/sh/commit/a03d8a0c995c6d452bfc31a7e72c52554d684748))
* **interp:** a copy's exit in its EXIT trap does not save it from its signal ([#7418](https://github.com/blairham/sh/issues/7418)) ([55331d2](https://github.com/blairham/sh/commit/55331d2703b672af07fc922d24559dc44dfac1f3))
* **interp:** a copy's untrapped fatal signal ends a body running a foreground program ([#7426](https://github.com/blairham/sh/issues/7426)) ([a5b8981](https://github.com/blairham/sh/commit/a5b898112d4ae550866fb01248a848cec865e735))
* **interp:** give a job its body's status when parentheses it ran died ([#7431](https://github.com/blairham/sh/issues/7431)) ([f26805b](https://github.com/blairham/sh/commit/f26805b0b454d94b38c1e5c332b1e598e76c4415))
* **interp:** give a job killed from inside one notice, naming what ran ([#7416](https://github.com/blairham/sh/issues/7416)) ([2f63b31](https://github.com/blairham/sh/commit/2f63b3181ffc1621d77637ed3c80be367e1b4546))
* **interp:** name the child a ( … ) starts in its killed notice ([#7429](https://github.com/blairham/sh/issues/7429)) ([ae79780](https://github.com/blairham/sh/commit/ae7978005671bcdae152c0cdb1493b6ce00fc5ba))
* **interp:** run no EXIT trap for a shell killed by its own KILL ([#7428](https://github.com/blairham/sh/issues/7428)) ([abafe36](https://github.com/blairham/sh/commit/abafe36d39713ddd8c61aab0a3ceff827e9ef09b))
* **interp:** spell a definition in a killed notice as a nested one ([#7432](https://github.com/blairham/sh/issues/7432)) ([c695dca](https://github.com/blairham/sh/commit/c695dcabee5cd3e6d3b205d0614fd9d85262a8ec))


### Performance

* **interp:** read a pattern's policy questions from its family once ([#7415](https://github.com/blairham/sh/issues/7415)) ([305e762](https://github.com/blairham/sh/commit/305e762305b856d27388a33a399e1abe3c117a5c))
* **interp:** read a plain assignment value without the tilde and equals passes ([#7427](https://github.com/blairham/sh/issues/7427)) ([c2a0c25](https://github.com/blairham/sh/commit/c2a0c2514c005730ab325c205f74471cbfb23e89))
* **interp:** read a subscript of one bare $name once ([#7423](https://github.com/blairham/sh/issues/7423)) ([ce1f776](https://github.com/blairham/sh/commit/ce1f776e87259a5ef17e392794e6e00bd20b2bc0))
* **interp:** run a declaration line of plain names by the plain builtin route ([#7413](https://github.com/blairham/sh/issues/7413)) ([559a887](https://github.com/blairham/sh/commit/559a887d4b8f381ce5aea207af285d02cb5450ea)), closes [#6373](https://github.com/blairham/sh/issues/6373)
* **interp:** run a plain builtin's line by a route beside simpleCommand ([#7409](https://github.com/blairham/sh/issues/7409)) ([d02a95b](https://github.com/blairham/sh/commit/d02a95b6cebdd18859ffe406695702e672d849e1))
* **interp:** take a declaration's name=$param operands by the plain builtin route ([#7414](https://github.com/blairham/sh/issues/7414)) ([ccce627](https://github.com/blairham/sh/commit/ccce62723bc5d9c62df616d38261be82f5e05733)), closes [#6373](https://github.com/blairham/sh/issues/6373)
* **interp:** take a plain declaration line without the utility's setup ([#7410](https://github.com/blairham/sh/issues/7410)) ([a02bd72](https://github.com/blairham/sh/commit/a02bd727ea7a5edb0ba21aebdb85285adc785dfe)), closes [#6373](https://github.com/blairham/sh/issues/6373)

## [0.0.41](https://github.com/blairham/sh/compare/v0.0.40...v0.0.41) (2026-11-04)


### Performance

* **interp:** leave out a declaration operand's hold when nothing can read it ([#7406](https://github.com/blairham/sh/issues/7406)) ([8b18994](https://github.com/blairham/sh/commit/8b189948b57d1ead4fe56a8da48e071ec9dc2ab2))

## [0.0.40](https://github.com/blairham/sh/compare/v0.0.39...v0.0.40) (2026-11-04)


### Fixed

* **driver:** a run of MainArgs takes its fatal-signal watch down as it returns ([#7372](https://github.com/blairham/sh/issues/7372)) ([28e2638](https://github.com/blairham/sh/commit/28e2638b9c5cb89128a10db5c3265753d14cc80c))
* **driver:** take a stop aimed at the shell before kill returns ([#7300](https://github.com/blairham/sh/issues/7300)) ([d94dd5f](https://github.com/blairham/sh/commit/d94dd5f040859c9e85c709521c269e3cd56248be))
* **interp/zsh:** a pipeline element keeps the parent's traps working in zsh ([#7346](https://github.com/blairham/sh/issues/7346)) ([8c89231](https://github.com/blairham/sh/commit/8c892312de95e996a64640252c7b87bc4aa7406a))
* **interp:** a bare array literal that fails to expand still makes the name an array ([#7315](https://github.com/blairham/sh/issues/7315)) ([83808f0](https://github.com/blairham/sh/commit/83808f0ba9dd54c159590723f8770149d11380fd)), closes [#7078](https://github.com/blairham/sh/issues/7078)
* **interp:** a bash declaration keeps the literals it placed when its utility refuses ([#7373](https://github.com/blairham/sh/issues/7373)) ([89bde19](https://github.com/blairham/sh/commit/89bde191f2b8cddcef5322b412812874e916d9da))
* **interp:** a bash prefix is refused word by word in written order ([#7340](https://github.com/blairham/sh/issues/7340)) ([e6b2478](https://github.com/blairham/sh/commit/e6b2478a3d8bcf308ea6a52bb1f4652f0c10b41a)), closes [#7095](https://github.com/blairham/sh/issues/7095)
* **interp:** a copy's untrapped fatal signal ends a body's wait at once ([#7386](https://github.com/blairham/sh/issues/7386)) ([f2b5175](https://github.com/blairham/sh/commit/f2b5175d1c6c863596ea5081e2f753e4110622ae)), closes [#7383](https://github.com/blairham/sh/issues/7383)
* **interp:** a declaration expands its array-literal operand where it is written ([#7312](https://github.com/blairham/sh/issues/7312)) ([d9059f9](https://github.com/blairham/sh/commit/d9059f9f19845de9c34bd7a3ee59bb5c030c53c0)), closes [#7075](https://github.com/blairham/sh/issues/7075)
* **interp:** a declaration under set -a takes the export attribute ([#7303](https://github.com/blairham/sh/issues/7303)) ([424f4f8](https://github.com/blairham/sh/commit/424f4f8fb2c155193863916178a9afa7a0ab4351))
* **interp:** a failed bare literal lists and keeps the name as the shell left it ([#7325](https://github.com/blairham/sh/issues/7325)) ([bb6a33f](https://github.com/blairham/sh/commit/bb6a33f458aacc93cb0e38f64e0ec51f62926c64)), closes [#7316](https://github.com/blairham/sh/issues/7316) [#7317](https://github.com/blairham/sh/issues/7317)
* **interp:** a group kill at a forked body's own pid is no such process without the monitor ([#7305](https://github.com/blairham/sh/issues/7305)) ([75dce60](https://github.com/blairham/sh/commit/75dce600e58877db5dc6598c2ca3625b16900ad6))
* **interp:** a ksh append to an array emptied by unset lands where ksh93 puts it ([#7394](https://github.com/blairham/sh/issues/7394)) ([13de311](https://github.com/blairham/sh/commit/13de3112019ae6bd11812adfb0ccae6fb4aedcbd))
* **interp:** a ksh call to a traced function works its prefix through again inside the body ([#7336](https://github.com/blairham/sh/issues/7336)) ([b4d38f6](https://github.com/blairham/sh/commit/b4d38f63433f52968e1afebff38ae51a2fcacf4a))
* **interp:** a ksh declaration operand through a reference is traced under the variable it lands in ([#7351](https://github.com/blairham/sh/issues/7351)) ([c60c921](https://github.com/blairham/sh/commit/c60c92168a8503974a0a612e953579a42bee287f)), closes [#7102](https://github.com/blairham/sh/issues/7102)
* **interp:** a ksh declaration over a function's own reference stores through it ([#7356](https://github.com/blairham/sh/issues/7356)) ([6b35e6c](https://github.com/blairham/sh/commit/6b35e6cb44b41d23590cc7da3ed5851642896ed9)), closes [#7352](https://github.com/blairham/sh/issues/7352)
* **interp:** a ksh element write through an element reference makes the element an array ([#7363](https://github.com/blairham/sh/issues/7363)) ([d3aa913](https://github.com/blairham/sh/commit/d3aa91357bbb30d3178ef98b45c026d291010b43))
* **interp:** a ksh frozen prefix entry is refused before the declaration's operands expand ([#7338](https://github.com/blairham/sh/issues/7338)) ([81bbb29](https://github.com/blairham/sh/commit/81bbb299ff2a832ce30d1a1c94b140e92150905c))
* **interp:** a ksh keyed literal assigned to an element nests a table ([#7396](https://github.com/blairham/sh/issues/7396)) ([98ac724](https://github.com/blairham/sh/commit/98ac72417ab10a79227f3ef3de0a4e602d1331c3))
* **interp:** a ksh name reference aimed at a non-name is an invalid variable name ([#7330](https://github.com/blairham/sh/issues/7330)) ([2b02c9f](https://github.com/blairham/sh/commit/2b02c9f927a2065a1f393390cca4402d67fd883b))
* **interp:** a ksh persisting prefix is stored ahead of a redirection that fails ([#7399](https://github.com/blairham/sh/issues/7399)) ([627ca04](https://github.com/blairham/sh/commit/627ca0461474620acbfbd599a0932f1d4b3a4332))
* **interp:** a ksh persisting prefix is stored ahead of the redirections ([627ca04](https://github.com/blairham/sh/commit/627ca0461474620acbfbd599a0932f1d4b3a4332)), closes [#6986](https://github.com/blairham/sh/issues/6986)
* **interp:** a ksh read through an element reference reads the nested element ([#7369](https://github.com/blairham/sh/issues/7369)) ([16295fb](https://github.com/blairham/sh/commit/16295fb246b7db47f5b0118b170400439267b707))
* **interp:** a ksh reference operation resolves through the reference already there ([#7359](https://github.com/blairham/sh/issues/7359)) ([dc9a828](https://github.com/blairham/sh/commit/dc9a82821c6161cdb2d5dcf1d247fcc8a0d22335))
* **interp:** a ksh subscripted prefix in a command's own scope is a fresh indexed array ([#7397](https://github.com/blairham/sh/issues/7397)) ([b7dbba5](https://github.com/blairham/sh/commit/b7dbba5bf9a007ee9d837fda48301534d22cd46c)), closes [#6982](https://github.com/blairham/sh/issues/6982)
* **interp:** a refused bash element write through an element reference gives up the line ([#7371](https://github.com/blairham/sh/issues/7371)) ([1c9f00a](https://github.com/blairham/sh/commit/1c9f00a81a8d2d613d9c35a1039e14242c1ac0c0)), closes [#7367](https://github.com/blairham/sh/issues/7367)
* **interp:** a trapped signal cuts a body's wait short, and a job's early signal lands after the shell goes on ([#7384](https://github.com/blairham/sh/issues/7384)) ([52532c4](https://github.com/blairham/sh/commit/52532c4b8453e8595d4df82f702fa5388c4d6175)), closes [#7086](https://github.com/blairham/sh/issues/7086)
* **interp:** a zsh appending literal with a subscripted element stores from the first position ([#7320](https://github.com/blairham/sh/issues/7320)) ([7a06f95](https://github.com/blairham/sh/commit/7a06f95128d7bc82693a1d788e91299b2db4972a))
* **interp:** a zsh subscripted literal places an empty element and refuses a negative subscript ([#7385](https://github.com/blairham/sh/issues/7385)) ([4f43692](https://github.com/blairham/sh/commit/4f43692d4549da2914eefdb55b651f677de54841))
* **interp:** an element's death by SIGPIPE leaves the outer PIPE handler alone ([#7314](https://github.com/blairham/sh/issues/7314)) ([9b52f23](https://github.com/blairham/sh/commit/9b52f23e2363794c9d59f462a152ed7930f4fa57))
* **interp:** an interactive ksh keeps a persisting prefix's entries ahead of a failed one ([#7349](https://github.com/blairham/sh/issues/7349)) ([251fa88](https://github.com/blairham/sh/commit/251fa88b48950a95e3dd963f4c48d321f23e5976)), closes [#7098](https://github.com/blairham/sh/issues/7098)
* **interp:** answer a ( ) or $( ) copy's signal before the list goes on ([#7360](https://github.com/blairham/sh/issues/7360)) ([170356f](https://github.com/blairham/sh/commit/170356f8cd5e8aa74c8b7d5fe6b66fe1f55e17bb))
* **interp:** answer a pipeline copy's signal to its body as the wait ends ([#7357](https://github.com/blairham/sh/issues/7357)) ([f3078eb](https://github.com/blairham/sh/commit/f3078eb35e48482b8d49335b1af55cc835f8820c))
* **interp:** answer a signal a child sent before it exited as the pipeline ends ([#7381](https://github.com/blairham/sh/issues/7381)) ([77667df](https://github.com/blairham/sh/commit/77667df282f2060ad17e56a1713a3f830b1fddbc))
* **interp:** answer a signal from another process as the pipeline ends ([#7376](https://github.com/blairham/sh/issues/7376)) ([a78013a](https://github.com/blairham/sh/commit/a78013a8083cd4df63f528da781ab895c1540982))
* **interp:** answer a signal from another process before an and-or list goes on ([#7368](https://github.com/blairham/sh/issues/7368)) ([d56112a](https://github.com/blairham/sh/commit/d56112a45eb675952ce20d958e3c90deb8755251))
* **interp:** answer a substitution's own kill $$ as its command ends ([#7374](https://github.com/blairham/sh/issues/7374)) ([8fa2f9e](https://github.com/blairham/sh/commit/8fa2f9e28005471b907cad4b7d9dfecbbc4a8dae))
* **interp:** bash's posix mode ends the shell on a refused subscripted prefix or reference aim ([#7344](https://github.com/blairham/sh/issues/7344)) ([355cba9](https://github.com/blairham/sh/commit/355cba93ce793ff004ac6c138b4eb8626a2cb346)), closes [#7343](https://github.com/blairham/sh/issues/7343)
* **interp:** every body around a subshell that signals the group dies of it ([#7313](https://github.com/blairham/sh/issues/7313)) ([139a027](https://github.com/blairham/sh/commit/139a027ccf11fa1be5a33a356891c0f84c5e1b73)), closes [#7245](https://github.com/blairham/sh/issues/7245)
* **interp:** ksh reads an appending subscripted literal over an indexed array that holds no element ([#7390](https://github.com/blairham/sh/issues/7390)) ([d6febc8](https://github.com/blairham/sh/commit/d6febc8e0d1bd3b6fd0fdd6331d1dbac2ae8f951))
* **interp:** move a gated walk's descriptors out of a park's way ([#7350](https://github.com/blairham/sh/issues/7350)) ([4d90b32](https://github.com/blairham/sh/commit/4d90b328ebf4d8c5148e6f4e60f35e5e5eef23a2))
* **interp:** name the signal that ended a body whose EXIT trap ran ([#7404](https://github.com/blairham/sh/issues/7404)) ([90d6808](https://github.com/blairham/sh/commit/90d6808cb231c4b475d2b598b76008842c08f79a))
* **interp:** open a regular file out of a park's way ([#7342](https://github.com/blairham/sh/issues/7342)) ([1ee6a31](https://github.com/blairham/sh/commit/1ee6a31c06d192d8927e4216ebb1bd9eb23d3ffe))
* **interp:** open a substitution's own pipe out of a park's way ([#7334](https://github.com/blairham/sh/issues/7334)) ([e730a82](https://github.com/blairham/sh/commit/e730a8272944c86149f6ea3e9d02eeb484879968)), closes [#7035](https://github.com/blairham/sh/issues/7035)
* **interp:** run a body's own handler as its kill returns ([#7353](https://github.com/blairham/sh/issues/7353)) ([1fd939a](https://github.com/blairham/sh/commit/1fd939af22dfa5f14f10ae180b3cfe11723ca708))
* **interp:** under set -m a $( … )'s own number names no group ([#7328](https://github.com/blairham/sh/issues/7328)) ([31c64b8](https://github.com/blairham/sh/commit/31c64b81f30c08b207269585cc3b841900fee021))
* **interp:** under set -m a body forked inside a forked body leads no group ([#7333](https://github.com/blairham/sh/issues/7333)) ([ccfadf9](https://github.com/blairham/sh/commit/ccfadf9eb95b2f5f50d2e62f2dca35666f8c3ad0))
* **interp:** under set -m a pipeline element and a &lt;(…) are the groups each dialect makes them ([#7326](https://github.com/blairham/sh/issues/7326)) ([267d65e](https://github.com/blairham/sh/commit/267d65e5e94edb8e135599871ea455394f4c1562))
* **interp:** under set -m a subshell's group kill reaches its own job, not the shell ([#7319](https://github.com/blairham/sh/issues/7319)) ([8eeb3b2](https://github.com/blairham/sh/commit/8eeb3b2be00d41dc9b5eb39eb08bb5b8d17fd2da))
* **interp:** zsh matches each word behind a declaration's assignment operand as it is expanded ([#7382](https://github.com/blairham/sh/issues/7382)) ([858c7a7](https://github.com/blairham/sh/commit/858c7a74a7886e047c2d9e7c4fa75b8bd7761da7))
* **interp:** zsh traces an arithmetic command's open line, a body's declaration and an empty for initializer as zsh does ([#7375](https://github.com/blairham/sh/issues/7375)) ([bf3f5aa](https://github.com/blairham/sh/commit/bf3f5aa9ce9fc9648cc9b225c3e79753cb96007c)), closes [#7108](https://github.com/blairham/sh/issues/7108) [#7117](https://github.com/blairham/sh/issues/7117) [#7118](https://github.com/blairham/sh/issues/7118)
* **interp:** zsh writes no trace line for a modifier that runs nothing ([#7348](https://github.com/blairham/sh/issues/7348)) ([ffe42b5](https://github.com/blairham/sh/commit/ffe42b57e8636386e6cb76f4b535ffad1df6a5d2))
* **interp:** zsh's declaration words outrank a same-named function, and command local declares under posixbuiltins ([#7379](https://github.com/blairham/sh/issues/7379)) ([65ca149](https://github.com/blairham/sh/commit/65ca1492ee810da0177d021e620f646ef584cb3f)), closes [#7127](https://github.com/blairham/sh/issues/7127) [#7128](https://github.com/blairham/sh/issues/7128)


### Performance

* **driver:** open darwin's signal pipe without the signal-mask thread ([#7400](https://github.com/blairham/sh/issues/7400)) ([735a212](https://github.com/blairham/sh/commit/735a2126307ea36fd83063930b1a1f8956547d46)), closes [#6491](https://github.com/blairham/sh/issues/6491)
* **driver:** the start no longer waits for the watch to take the signals the runtime drops ([#7264](https://github.com/blairham/sh/issues/7264)) ([59ff1e9](https://github.com/blairham/sh/commit/59ff1e9e8d7f36cadf7ee9bcba586d980599d36a))
* **interp:** put an empty shadow over a still-plain name back in one step ([#7405](https://github.com/blairham/sh/issues/7405)) ([0be21bd](https://github.com/blairham/sh/commit/0be21bd158e52da343148274e925bc1241a1bb67))

## [0.0.39](https://github.com/blairham/sh/releases/tag/v0.0.39) and earlier

Releases up to `v0.0.39` predate this file. Each one's notes are on its
GitHub release page.
