# 贡献与 PR 流水线

> 一个 PR 从提交到可以合并：提交前要做到什么，CI 按改动跑哪些检查和测试，唯一的门禁检查 `pr-ok`，CI 通过后的 AI 评审报告，代码扫描，以及怎么在自己机器上跑同样的检查。约定本身见 [CONTRIBUTING.md](../CONTRIBUTING.md)。
> 状态：在开发机上（2026-11-16，RHEL 8，x86-64）跑过：actionlint 检查四个工作流（2026-11-18 起五个，加上 `fuzz`；2026-11-23 起六个，加上 `coverage`；2026-11-28 起七个，加上 `fuzz-weekly`）；`scripts/ci_plan_test.py`、`scripts/ai_review_test.py`（假的 GitHub 接口、假的模型服务）和 `scripts/yocto_check_test.py`（2026-11-21 起加上 `scripts/yocto_jobs_test.py`、`scripts/doctor_test.py`、`tools/gomodinc_test.py`，2026-11-23 起加上 `scripts/coverage_test.py`，在开发机上跑过；2026-11-29 在 GitHub 的 `checks` 里跑过，通过）；`scripts/yocto-check.py` 和仓库的检查脚本；在临时克隆里对合成的提交跑 `scripts/ci-plan.py`。GitHub 上：`platform` 工作流手动触发跑通过（2026-11-18，`a3857c8`）；2026-11-29 在 main（`9ea240a`、`2a35a76`）和 dev（`ac4951d`、`24dddeb`）上各手动跑了两次，`pr-ok` 每次都失败：`race` 每次都失败（§2），dev 第一次的 `yocto` 装 busybox 时连不上 Ubuntu 的软件源（§9），别的作业都通过；PR 触发还没跑过，AI 报告没有对真的模型跑过（没有提交触发它，跳过了）：这两项**未验证**。

## 1. 提交之前

- 做什么：内置应用、示例和 SDK 里方便应用的部分还没做的事列在 [48](48-app-todo.md)，每一条写着从哪里做起、怎么测、多大，适合新手的标了出来；动手以前在 issue 里说一声做哪一条。维护者做系统时发现的应用层的活也记在那里，当时不做。
- 每个提交都签 DCO：`git commit -s`（`scripts/check-dco.sh` 检查）。
- 代码是英文的，注释也是；中文只在数据里（语言目录、manifest、自测脚本、`sku/`、`testdata/`、`docs/`）。界面文字是英文消息，经 `tr.T` 等翻译调用，新消息要有 zh-Hans、zh-Hant 和 es 的翻译（`make test` 和 CI 的 `i18n-check.py` 对 zh-Hant、es 加 `--strict`，缺一条就失败，[22](22-developer-api.md) §9.1）。
- 系统和应用共用的名字写在 `ui/`、`svc/` 的常量里；改了 `ui` 包要重新生成 TypeScript 类型（`go run ./tools/tsgen`）。
- 改了 `go.mod`、`go.sum` 里的模块：`make gomods` 重新生成 Yocto 配方的 Go 模块清单，和它们一起提交（要联网和不比 go.mod 的 `go` 行旧的 Go）。`checks` 里的 `gomodinc.py --check` 只看模块，`go mod tidy` 挪动注释和 `// indirect` 不算；忘了的话 `make yocto-build` 也会先自己生成（[13](13-prototype.md) §5.1）。
- 改了 `paint/`、`gui/` 的 `Cargo.lock` 或 `Cargo.toml` 的依赖、特性：`make crate-licenses` 重新生成 phone-paint、phone-gui 配方的 crate 许可清单（`<配方>-licenses.inc`，[24](24-sku-framework.md) §8.5），和它们一起提交（要 cargo 和 crate：联网，或者先 `cargo fetch`）。`checks` 里的 `cratelicenses.py --check` 只比对文件头记的摘要（`Cargo.lock` 的包、`Cargo.toml` 里选 crate 的表、配方开的特性），不用 cargo；忘了的话 `make yocto-build` 也会先自己生成。
- 构建出来的东西不进 git：在源码目录里 `go build` 留下的程序删掉或写进 `.gitignore`。`scripts/binary-check.py`（`make test`、`checks`、`make publish`）查发布会提交的文件（跟踪的，和没被忽略的未跟踪文件），其中有程序（ELF、Mach-O、PE 开头）或大于 512 KiB 的文件就失败；确实要放进来的大文件写进它的 `BIG`，带上限和理由（现在有拼音词库 `ime/data/zh.tsv.gz`，约 620 KiB，和文档 [24](24-sku-framework.md)、[40](40-testing.md)、[45](45-6t-checklist.md) 的中英两份（文本，到上限前按节拆开），上限都是 1 MiB）。512 KiB 高于每类正当文件里最大的（2026-11-29：文档 `docs/en/39-oneplus-6t.md` 501 KiB，离上限只差 11 KiB；`shell/selftest.script` 310 KiB，示例视频 300 KiB，示例照片 210 KiB，`docs/img` 的图 193 KiB），低于最小的 Go 程序（空程序 1.5 MiB）和 phone-paint（2.2 MiB）。
- 修 bug 要带一个没修时会失败的测试；测试分哪几层、怎么写自测用例、发布前跑什么，见 [40](40-testing.md)。
- 文档跟着代码改：中文在 `docs/`，英文译文同名放在 `docs/en/`，结构一致；计划中或模拟的东西标 **未实现**、**未上真机**、**未验证**。
- 维护者看的规则写在 [.github/ai-review/rules.md](../.github/ai-review/rules.md)，AI 评审报告（§5）也按它评。

## 2. 流水线

| 工作流 | 什么时候跑 | 做什么 |
|--------|-----------|--------|
| `platform`（[ci.yml](../.github/workflows/ci.yml)） | PR；手动（往 main 发布后：`gh workflow run platform`） | 计划 → 快速检查 → 按计划跑的构建和测试 → 门禁 `pr-ok` |
| `codeql`（[codeql.yml](../.github/workflows/codeql.yml)） | 改到 Go、JavaScript / TypeScript 或工作流的 PR；手动（扫 main，安全页里的告警以它为准） | 代码扫描（§6） |
| `ai-review`（[ai-review.yml](../.github/workflows/ai-review.yml)） | `platform` 在 PR 上通过之后；手动 | AI 评审报告（§5） |
| `release`（[release.yml](../.github/workflows/release.yml)） | 手动（Actions › release › Run workflow，§12） | 构建 x86-64 Linux 的平台（带 `kario` 命令）、phone-paint 和文档的包，建一个发布：默认是草稿、预发布，说明取自树里的一个文件或由 GitHub 生成 |
| `fuzz`（[fuzz.yml](../.github/workflows/fuzz.yml)） | 只手动（Actions › fuzz › Run workflow；`targets` 是对 `make fuzz-list` 的名字的正则，`minutes` 是每个目标的分钟数，默认 10） | 每个模糊测试目标一个作业：`make fuzz` 的（Go 的，和 ASan、UBSan 版 C/C++ 测试程序的 Go 驱动）和 `make fuzz-libfuzzer` 的（同样的测试程序的 libFuzzer 版）；语料按目标存在缓存里接着跑，失败的输入作为产物上传、运行失败（[17](17-app-sandbox.md) §9.2）；2026-11-19 在 GitHub 上手动跑过一次（`targets` 为 `libfuzzer|cfuzz`，每个 1 分钟），通过 |
| `fuzz-weekly`（[fuzz-weekly.yml](../.github/workflows/fuzz-weekly.yml)） | 每周一 03:23（UTC，定时的运行只从默认分支起）；手动（Actions › fuzz-weekly › Run workflow） | 十个 libFuzzer 目标各一个作业，各变异 5 分钟（`make fuzz-libfuzzer FUZZTIME=5m`）；`make fuzz` 的 Go 目标每组至多 10 个、一组一个作业（`scripts/fuzz-weekly.py`，同时至多 4 组），每个目标 5 分钟，一个失败不停下组里后面的（[40](40-testing.md) §4）；每个目标的语料和 `fuzz` 用同一个缓存的键；失败的输入和长大的语料作为产物上传；不挡任何东西（[17](17-app-sandbox.md) §9.2）。GitHub 上的两次运行（2026-11-30、12-07）都因 telephonyd 服务端的超时失败，那个已修好；之后还没跑过，Go 的作业（2026-12-20 加的）也没跑过：**未验证** |
| `coverage`（[coverage.yml](../.github/workflows/coverage.yml)） | 只手动（Actions › coverage › Run workflow；`parts` 是 `make coverage` 的几部分，空着就是全部） | 一个作业跑 `make coverage`（[40](40-testing.md) §7）：Go 的单元测试和整份文本自测合并的覆盖率，phone-paint、telephonyd、C SDK 的测试和 Node.js 下的 JavaScript；报告作为产物 `coverage-report` 上传，摘要写进运行摘要。不在 PR 上跑：比 `go` 和 `selftest` 两个作业加起来还长（开发机上 30 分钟）。在 GitHub 上**未验证** |

运行记录只留每个工作流最新的 3 次（含 Pages 的部署）：`platform`、`fuzz`、`fuzz-weekly` 和 `coverage` 最后的 `prune` 作业删掉更早的，连同日志和产物（`scripts/ci-prune.sh`，kario-internal 的 `internal` 也一样）；手动清理：`sh scripts/ci-prune.sh [-n] kario-os/kario 3`，`-n` 只列出不删。

`platform` 的作业：

```
plan -> checks -> go, go-shell, race, race-shell, jsrt-sanitize, node-newest, tutorials, telephonyd, mm, web-sandbox, capi, sku, paint, gui, ts, selftest, pixel, yocto
        dco (pull requests only)       (each runs only when the plan needs it)
plan -> checks -> libfuzzer-replay     (every run, whatever changed)
all of the above -> pr-ok              (the one check branch protection requires)
pr-ok -> prune                         (only the newest 3 runs of each workflow stay)
platform passed on a pull request -> ai-review (workflow_run) -> one comment on the pull request
```

- `plan` 跑 `scripts/ci-plan.py`：PR 的检出是合并提交，它比较合并提交和它的第一个父提交（要合进去的基线），得出每个方面要不要跑、跑哪些 Go 包，写进作业的输出和作业摘要。
- `checks` 每次都跑，几分钟内结束：仓库的检查脚本（`no-chinese`、`i18n-check`、`const-check`、`license-check`、`docs-links`（文档里的链接和节号，代码里引用的文档的节都在）、`docs-en-check`、`docs-busybox-check`（手机清单 [47](47-6t-checklist-part1.md)、[45](45-6t-checklist.md)、[46](46-qcm6490-checklist.md) 的代码里 `head`、`od` 只用镜像的 busybox 认的写法：`head -n N`，精简版 `od` 的选项）、`binary-check`、`statefile-check`（状态整份写：Go 只经 `statefile`，C、C++、Rust 和手机镜像的脚本不直接写，[11](11-platform-architecture.md) §17）、`gomodinc.py --check`、`cratelicenses.py --check`），bootloader 的规矩的测试（`make bootpolicy-test`，带 AddressSanitizer 和 UBSan，[43](43-phone-partitions.md) §8.8.4），CI 和构建脚本自己的测试（`ci-plan`、`ai-review`、`yocto-check`、`yocto-jobs`、`doctor`、`coverage`、`binary-check`、`docs-links`、`docs-en-check`、`docs-busybox-check`、`kario-bsp`、`i18n-check`、`statefile-check`、`gomodinc`、`release`（发布的工作流、问题模板、检查发布的命令，§12）、`kernel-contract`（内核契约的检查，[24](24-sku-framework.md) §8.10）、`ci-apt`（作业装软件包的脚本，见下）），改到的 Go 文件的 gofmt，计划里的 Go 包的 `go vet -composites=false`，改到的 shell 脚本的 shellcheck（出错就失败；新加的脚本连警告也不许有），改了工作流时的 actionlint，改了 `paint/`、`gui/` 时的 rustfmt（这两个 crate 现在没按 rustfmt 排版，只警告；哪个目录里有了 `rustfmt.toml` 就对它强制）。`dco` 检查 PR 的每个提交都签了名。
- 构建和测试的作业等 `checks` 通过才开始：格式不对的 PR 不占用跑测试的机器。
- 软件包：每个作业的 Ubuntu 软件包都经 `scripts/ci-apt.sh` 装，步骤写作 `sh scripts/ci-apt.sh apt-get install -y <包>`，放在 `actions/checkout` 之后，步骤上不写 `sudo`（脚本自己用 `sudo` 调 `apt-get`）。运行器的 Azure 镜像有时慢成涓流，apt 自己的超时只在一直收不到字节时才断，一个作业就会把时限耗在装包上被取消（2026-12 一次 `capi` 作业 15 分钟到了还在装）。所以脚本给每次尝试一个时限（240 秒，`apt-get update` 和 `apt-get install --download-only` 合起来），最多 3 次、一共 12 分钟，每隔一次不用 Azure 镜像（换上 `/etc/apt/apt-mirrors.txt` 去掉它的一份，结束时换回原来的），已经下好的文件留着；全下完了才 `apt-get install --no-download` 安装。apt 不认识的包（`Unable to locate package`、`has no installation candidate`）马上失败，不再试；3 次都没下完也失败，什么也不装。步骤上留着 `apt-get install -y <包>` 这几个词，读工作流的（`scripts/ci_apt_test.py`，kario-ci 的 cirun）照旧从这里读出包。`scripts/ci_apt_test.py` 对着假的 `apt-get` 演涓流的镜像被截断后换另一个镜像、不认识的包、次数用完，并检查每个工作流的 apt 步骤都这么写、在检出之后、在仓库根目录跑。GitHub 的机器上（cirun，2026-12-24，kario-ci 51616316107），先删掉 `ninja-build`、清空 apt 的缓存，`capi` 的步骤经脚本从 Azure 镜像 5 秒下完装好，之后 `make capi` 通过，`kario-no-such-package` 试一次就以 apt 的退出码 100 结束。让 Azure 镜像慢成涓流时（指向本机一个每 2 秒发一个字节的服务，kario-ci 51619354090），旧步骤的 `apt-get update` 到 120 秒被截断时还在跑；脚本（每次 90 秒）在 90 秒截断第 1 次，第 2 次从 `archive.ubuntu.com` 装好 `ninja-build`，从开始共 108 秒，镜像列表换回了原来的。51616316107 的一台机器的列表里排第一的是 `us-west-2.ec2.archive.ubuntu.com`，不是 Azure 镜像；这样的机器上脚本不动列表，只限时、重试。作为 `platform` 的作业在 PR 上还没跑过：**未验证**。
- 缓存：Go 模块和构建缓存（`setup-go`），cargo 的注册表和 `target/`（按 `Cargo.lock`），npm（`setup-node`）。同一个 PR 推了新提交，旧的运行被取消。每个工作流默认只有 `contents: read`（`ai-review` 另有 `pull-requests: write`，§5；`release` 建发布，是 `contents: write`）；要多的作业自己声明（`prune` 的 `actions: write`，CodeQL 分析的 `security-events: write`）。
- Node.js：起 Node.js 的测试在 `go`（`jsrt` 的 node 引擎、`cmd/kario`，还有 `tools/cfuzz` 和日历的测试）、`go-shell`（`shell` 的测试）、`race` 和 `race-shell`（同样这些包在 `-race` 下）、`jsrt-sanitize`（`jsrt`）、`tutorials`（教程）和 `ts`（Kario Studio）作业里，它们都用 `setup-node` 固定在 kario 支持的最老的大版本 22（kario 要 22.15 或更新），不用 runner 镜像自带的那个：镜像一更新它就悄悄变了。别的工作流里起 Node.js 的作业也固定在 22：`fuzz` 的作业（日历的 `FuzzICS`、`tools/cfuzz` 的 `FuzzTextDecoder` 起它）、`coverage`，和 `codeql` 分析 JavaScript、TypeScript 的那个（CodeQL 的 TypeScript 提取器起 `PATH` 上的 Node.js）；`fuzz-weekly` 只跑 libFuzzer 的 C、C++ 目标，不起 Node.js。`22` 只定大版本，小版本是 runner 的工具缓存里的那个 22.x，不一定是 22.15。`node-newest` 作业在最新的大版本 24 上把 Node 运行时的测试再跑一遍（`go test -run 'Node|Fetch' ./jsrt`、`go test ./cmd/kario`），`sdk/ts/node/`、`jsrt/`、`cmd/kario/` 下或 `sdk/ts/embed.go`、`sdk/c/include/kario_native.h` 有改动时跑（`embed.go` 写出运行时、定 node 的选项、用 `kario_native.h` 编运行时加载原生模块的插件），和 `go` 作业同时跑：两个大版本的 `fetch`（22 带 undici 6，24 带 undici 7）解析响应头就不一样（`jsrt/fetchhead_test.go`）。它不编 kario-jsrt，所以 kario-jsrt 自己的用例在这里跳过（它们和 Node 的版本无关，`go` 作业跑）；`shell`、`tools/cfuzz` 和日历起 Node 的测试只在 22 上跑。开发机上（2026-11-28）只给 4 个核（`taskset -c 0-3`）、没有 kario-jsrt 时，这两条命令在 Node 24 上跑了 76 秒（测试已编好，`jsrt` 50 秒，`cmd/kario` 21 秒）；加上装 Go 和编测试，作业预计 3–5 分钟。GitHub 上 2026-11-29 跑过（main、dev 各两次），都通过，各约 2 分钟。
- `go test ./shell` 的端到端测试（`TestSelftestScenario`）把自测脚本按其中的 `#part <名字>` 行分成几部分，每部分在自己的子进程里、自己的一套服务上同时跑；在进程里起 Shell 的测试也各自在子进程里跑（Shell 会设进程的界面语言，同一进程里别的 Shell 都读它），换机在这里监听空闲端口，不占 47800。开发机上（2026-11-19，48 核，负载 4–7）整个包从 627 秒降到 155–163 秒（只给 4 个核时 168 秒），最长的是 `chat` 部分，约 142 秒；`make selftest` 照旧按顺序跑整个脚本。新加的自测用例归它上面最近的 `#part` 行；要用到别的部分里的用例留下的东西（配对的耳机、通话记录、照片）时，放进那一部分。
- `go` 和 `go-shell` 作业里每个包的测试都用 `go test -shuffle on` 跑，Shell 包也一样，每次一个新的顺序（种子在日志里，`-test.shuffle <种子>` 重放）：一个测试读的东西它自己设（语言经 `i18n/i18ntest`，读号码的地区，时区），它改过的进程状态（包里的变量、环境变量、日志的前缀）结束时用 `t.Cleanup` 放回，一个测试要靠排在前面的测试留下的东西才过时，换了顺序就失败（[40](40-testing.md) §6）。2026-12-19 起是 `apps`、`examples`、`sdk` 下的包（那时 `scripts/ci-plan.py` 的 `SHUFFLED`，输出 `go_shuffled`），2026-12-21 起是全部的包：这个作业的 `go test`（Shell 以外的包）和 `go-shell` 的（Shell 包，分两部分）都带 `-shuffle on`，`scripts/ci_plan_test.py` 检查这一点。多花的时间：量不出来。作业本来就是 `-count=1`，不用测试缓存；cirun 上三台机器各自先后跑原来的步骤（Shell 以外的包按源码的顺序一个 `go test`，`apps`、`examples`、`sdk` 下的再打乱一个）和现在的（一个 `go test`，全部打乱），五轮完整的比较里原来的 212–256 秒，现在的 195–238 秒，每轮现在的都快 12–20 秒（kario-ci 50779823329、50784330204）；Shell 包按源码的顺序跑一次 1402 秒，打乱的十四次 1189–1463 秒。`make test` 照旧按源码的顺序跑、用测试缓存（[40](40-testing.md) §6）。
- `go-shell` 作业跑 Shell 包的测试（`go` 作业把它留给这里），同时在两台机器上跑（`matrix: part: [1, 2]`），和 `go` 作业一样带 `-count=1`、`-shuffle on`、`-timeout 30m`。整包在 GitHub 的机器上已经离这个上限只有几分钟（2026-12-21/22 六次 1328–1516 秒，[40](40-testing.md) §6），机器慢一点运行就失败。plan 的 `go_shell` 说要测的包里有没有 Shell 包，没有时两部分都跳过；只有 Shell 包时（只改了它的测试）`go_rest` 让 `go` 作业不跑。两部分和 `race-shell` 的一样：一个正则表达式，工作流的 `SHELL_PART1`（2026-12-22 起是 `^(TestSelftestScenario$|Test[A-M]|TestTeePIN)`，下一条说为什么），两个作业都按它分；第 1 部分跑它选中的测试（`-run`），第 2 部分跳过这些（`-skip`）。`scripts/ci_plan_test.py` 读出包里的顶层测试（`Test…`、`Fuzz…`、`Example…`），照 Go 的 `testing` 包的规则算出每个在哪部分跑，有一个哪部分都不跑或两部分都跑就失败（正则表达式里有 `/` 时 `-skip` 只算部分匹配，两部分都选中的测试就两边都跑），哪个作业不再用 `"$by" "$SHELL_PART1"` 跑它那部分也失败。GitHub 的机器上（cirun，2026-12-22，kario-ci 50922006759）第 1 部分三次 648–723 秒，第 2 部分三次 766–777 秒（包的时间；带 `-v` 的两次，50918502974，714–775 秒和 798–817 秒，两次里 2284 个顶层测试都正好在一个部分里跑）；加上准备和构建，每部分的作业 14–18 分钟。在整个 ci.yml 的一次运行里（kario-ci 50933500091，2026-12-22），两部分的测试步骤（含编译测试程序）是 721 秒和 833 秒。这些是原来的分法（`^(TestSelftestScenario$|Test[A-M])`）；TEE 的 PIN 测试挪进第 1 部分以后（下一条），第 1 部分三次 801–834 秒，第 2 部分三次 668–708 秒（kario-ci 50992541558，2026-12-22），都离 30 分钟的 `-timeout` 很远；TEE 的失败测试不再每个情况等满一分钟以后（下一条末尾），第 1 部分 621 秒，第 2 部分 549 秒（各一次，kario-ci 51030583381，2026-12-22）。
- `race` 和 `race-shell` 两个作业在 `go`、`go-shell` 作业要跑的包里有不怕竞争检测的包时，把其中要跑的那些包的测试在 `-race` 下再跑一遍，各在自己的机器上，和它们同时跑：Shell 包在 `race-shell` 里，别的包在 `race` 里用一个 `go test` 跑（Shell 包的端到端场景旁边别的包里对时间敏感的测试抢不到处理器，`go` 作业因此把它交给 `go-shell`；分开以后两边互不遮住，也不用等着对方）。哪些包写在 `scripts/ci-plan.py` 的 `RACE_PKGS`：2026-12-13 起是有测试的全部 140 个包（不进的写在 `RACE_LEFT_OUT` 里、带原因，现在是空的：原来不进的 `audio/opusfile`、`audio/voice`、经它编语音消息的 `examples/chat-sample` 和测试里用它编码的 `audio/internal/opusdec` 都停在 opus-go 的指针检查，现在两个作业都带 `-gcflags="$RACE_GCFLAGS"`，只对 opus-go 关掉 checkptr，`make race` 也一样，[40](40-testing.md) §7）；有测试的包两边都不在时 `scripts/ci_plan_test.py` 失败，新包有了第一个测试就得归进一边。计划把这次要跑的交给作业（`race_packages` 是 Shell 包以外的，`race_shell` 说 Shell 包跑不跑）：只改了 Settings 的测试时只跑 `race`，里面只有 Settings，`race-shell` 不跑。开发机上（2026-11-21）Shell 包在 `-race` 下 418 秒（48 核），只给 4 个核（`taskset -c 0-3`，GitHub 给公开仓库的 ubuntu-24.04 机器是 4 个核）时 436 秒，约是不带 `-race` 的 2.6 倍；限时和 `go` 作业一样（`race-shell` 的 `-timeout` 2026-12-22 起是 36 分钟，见本条末尾）。GitHub 上 2026-11-27 跑过（dev、main 各一次，那时只有 Shell 包），都通过；2026-11-29 加上 Settings、`sdk` 以后跑过（main、dev 各两次），每次都失败：Shell 包的 `TestTheLoopPetsSystemdsWatchdog` 报了数据竞争（测试结束时 `screenLogTo` 换回 `ScreenLog`，Shell 的循环还在读它，`shell/screen.go`），Shell 包在 `-race` 下 555–779 秒；2026-12-01 跑过（dev、main 各一次），都通过，Shell 包 684–693 秒，Settings 6 秒，`sdk` 2 秒，整个作业 14 分钟。这些包按开发机上量的时间（[40](40-testing.md) §7）估计放在一个作业里要 20 分钟左右；负责人定了拆成两个（2026-12-04）：`race-shell` 约 12 分钟（Shell 包），`race` 约 8 分钟（别的 126 个包），各自的限时和 `go` 作业一样是 45 分钟。后来 Shell 包一台机器放不下了：2026-12-17 它在 GitHub 上的 `-race` 运行超过了 30 分钟的 `-timeout`（wt-photodecode 的 cirun 50092602066；场景是并行测试，等别的测试跑完才开始，只剩 1 分 31 秒），2026-12-18 不设这个限时量了一次，整包 1897 秒，单跑场景 291 秒，场景以外的测试一共 1901 秒（并行测试开始之前就用了 1223 秒；cirun 50141004219）：长不在场景。所以 2026-12-18 起 `race-shell` 同时在两台机器上跑（`matrix: part: [1, 2]`），用一个正则表达式 `^(TestSelftestScenario$|Test[A-M])` 分开（2026-12-22 起是工作流的 `SHELL_PART1`，`go-shell` 也按它分，见上一条）：第 1 部分跑它选中的测试（`-run`：场景和 A–M 开头的测试），第 2 部分跳过这些（`-skip`：N–Z 开头的测试和 fuzz 的种子），每个测试正好跑一次；`scripts/ci_plan_test.py` 检查每个顶层测试正好在一个部分里跑（见上一条）、场景在第 1 部分、每部分至少有包里三分之一的测试。第 1 部分跑了 3 次，970–1103 秒，第 2 部分跑了 5 次，794–991 秒（包本身的时间；cirun 50149257773、50157377045，2026-12-18），离 30 分钟的 `-timeout` 至少还有 11 分钟；作业连准备一共 17–22 分钟，有一次 38 分钟，那次光是机器的准备就用了 17 分钟。此后测试变多了：2026-12-22 整个 ci.yml 的一次运行里（kario-ci 50933500091）两部分的测试步骤（含编译带 `-race` 的测试程序）是 1298 秒和 1595 秒，第 2 部分离 `-timeout` 只剩几分钟。于是同一天量了每个顶层测试的时间（`go test -json`，两个作业的两部分各两次，cirun 50983251833）：一部分的时间大半是一个接一个跑的测试（不调 `t.Parallel` 的），`-race` 下第 1 部分 600–728 秒、第 2 部分 899–1064 秒；并行的测试等它们跑完才一起跑，第 1 部分 425–452 秒（场景 317–333 秒），第 2 部分 466–519 秒。第 2 部分里 TEE 的四个 `TestTee…Failures` 一共 254–257 秒，每个 61–67 秒，带不带 `-race` 都一样：是在等。分法因此改成 `^(TestSelftestScenario$|Test[A-M]|TestTeePIN)`：九个 `TestTeePIN…` 测试都是一个接一个跑的（`-race` 下一共 168–183 秒，不带 137–138 秒），挪进第 1 部分，两边的并行测试都不动；wt-cishellsplit 建议的 `Test[A-R]` 会把 `-race` 下约 720 秒的并行测试挪到场景旁边，按量到的时间算第 1 部分要 1340–1490 秒，和原来的第 2 部分差不多长。新分法下 `-race` 的第 1 部分 8 次 1313–1487 秒，第 2 部分 7 次 1125–1374 秒（包的时间；cirun 50992541558、51001582025、51008847723），原来的分法同一天第 1 部分 1055–1212 秒，第 2 部分 1345–1557 秒：最长的那部分短了一点，可两部分加起来有 2500–2750 秒，同样的测试换一台机器又差一到两成，两部分怎么分都不能让每部分稳在 22 分钟以下。所以 `race-shell` 的 `-timeout` 同时从 30 分钟提到 36 分钟，作业的限时还是 45 分钟：准备、`make` 和编带 `-race` 的测试程序在 cirun 上用了 3–7 分钟，挂住的测试仍然先碰到 `-timeout`、打出各个 goroutine 的栈，不是作业被取消；`scripts/ci_plan_test.py` 检查 `go-shell` 和 `race-shell` 的 `-timeout` 加 9 分钟不超过作业的限时。测试再多下去，下一步是给 `race-shell` 第三部分（第二个正则表达式）。同一天 TEE 的失败测试不再等满一分钟：只带限时的 TEE 步骤（`tee-data 300` 这样只有一个数）原来用 `lastNum` 读参数，单独一个数它不当限时，步骤就按默认的 60 秒等，`TestKeystoreTEEFailures` 里两个情况、`TestTee{Data,Reset,PIN,PINEnroll}Failures` 里各一个情况（没有 tee-supplicant）都等满一分钟才看到要的失败。这六个步骤（`tee-clients`、`keystore-tee`、`tee-data`、`tee-reset`、`tee-pin`、`tee-pin-enroll`）改用 `onlyNum` 以后（和 `painted`、`vibrated` 一样，`TestTeeStepTimeoutAlone` 检查；`selftest.script` 里写的都是 60000，和默认一样，自检的限时不变），这五个测试一轮从 368 秒（`-race` 下 385 秒）变成 13 秒（`-race` 下 32 秒），第 1 部分少约 236 秒，第 2 部分少约 119 秒，带不带 `-race` 都一样（cirun 51029203991、51030583381）。之后 `-race` 的第 1 部分 1249 秒，第 2 部分 1260 秒（各一次，cirun 51030583381）：两部分差不多长，分法和 36 分钟的 `-timeout` 都不变。`make race`（构建主机上的，48 核，`-timeout 60m`）还是整包一起跑 Shell 包。
- `jsrt-sanitize` 作业在 `go` 作业要跑 `jsrt` 包时，把 kario-jsrt 带 AddressSanitizer 和 UBSan、带 ThreadSanitizer 各编一份，`jsrt` 包的测试对着每一份再跑一遍（`make jsrt-asan`、`make jsrt-tsan`，两台机器，和 `go` 作业同时跑），有一份报告就失败（[40](40-testing.md) §8）。改 kario-jsrt 的 C 源码、它的测试或它们依赖的东西的每个 PR 都跑，不等定时：它的测试在开发机上 95–98 秒（不带 sanitizer 86 秒），多出来的主要是冷构建（ASan 约 2.3 分钟，TSan 约 1.1 分钟），而它找的是只在这里看得见的释放后使用和数据竞争。GitHub 上 2026-11-27 跑过（dev、main 各一次），两份都失败：失败的是 `TestNodeFetchResponseHeaders` 的三个子用例（作业用的是运行机自带的 Node.js 22：它的 fetch 收下了名字不是 token 的回应头、接上了折行，开发机的 Node.js 24 都拒绝；Node 运行时现在自己拒绝这种名字，测试按 Node 的版本等折行的结果），不是 sanitizer 的报告；2026-11-29 又跑过（main、dev 各两次），两份每次都通过（[40](40-testing.md) §8）。
- `libfuzzer-replay` 作业每次都跑，不管改了什么（和 `checks` 一样在计划的 `jobs` 里，`pr-ok` 要它成功）：用 runner 上的 clang 19 编出十个 libFuzzer 目标，各在提交的种子上跑一遍（`make fuzz-libfuzzer-replay`，`-runs=0`，不变异），一个种子崩溃、泄漏或超时就失败，那个输入作为产物上传。种子跑完不到 1 秒，作业的时间花在装 clang 和编译上（开发机上 1 分 42 秒）。变异的模糊测试在每周的 `fuzz-weekly` 和手动的 `fuzz` 里（[17](17-app-sandbox.md) §9.2）。GitHub 上 2026-11-29 跑过（main、dev 各两次，那时是七个目标），都通过，1 分 20–43 秒；十个目标都在时 2026-12-12 在 main、dev 上跑过，都通过（2 分 20 秒、3 分 52 秒）。
- `paint` 作业跑 clippy 和 `cargo test --profile checked`（[40](40-testing.md) §6），先装上 phone-paint 的测试要的：设备的字体（`fonts-noto-cjk`）和 Mesa 的 EGL、GLES 2（`libegl1`、`libegl-mesa0`、`libgles2`：`gpu.rs` 打开 `libEGL.so.1`，它的 surfaceless 平台在 Mesa 的 `libEGL_mesa.so.0` 里，还有 `libGLESv2.so.2`；llvmpipe 在 `mesa-libgallium` 里，`ubuntu-24.04` 的镜像里已经有，`libegl-mesa0` 也依赖它）。GPU 路径的测试（`gpu::tests`，`main.rs`、`layers`、`raster`、`timing` 里起 `Gpu::headless` 的测试）在那里和开发机上一样在 llvmpipe 上合成。日志里有一行 `no fonts: skipped` 或 `no GPU` 它就失败：在 llvmpipe 上跑不了的测试换个说法写明原因。2026-12-09 以前这个作业没有 EGL，GPU 的测试在那里一个也没跑，每个 0.00 秒算通过（夜间第 372 轮）；装上以后 GitHub 的机器上 49 个 GPU、光栅、计时的测试一个一个跑共 42–44 秒（以前 0.1 秒），整套 348 个 76–84 秒，最长的是 `the_gpus_memory_stays_bounded_over_a_long_session`（19.5 秒）和 `what_the_gpu_holds_at_each_size`（14.4 秒）；故意改错的一个像素断言在那里失败。
- `web-sandbox` 作业跑 `make web-sandbox-test`（[40](40-testing.md) §4）：网页视图在 Shell 给它的 6T 沙箱里（网页 uid、命名空间、Landlock、seccomp、镜像的解析器文件），在 6T 的 Mesa 上，在 Podman 容器里（运行器镜像自带的 Podman，和 `mm` 一样）。运行器的内核有 Landlock，开发机的没有，所以沙箱的文件规则只在这里定期测到；日志里有测试跳过，或者没有一行 `Landlock ABI` 大于 0，作业就失败。网页视图、phone-sandbox、沙箱、Shell 的沙箱策略和起网页进程的代码、这个测试本身改了时跑（`scripts/ci-plan.py` 的 `WEB_SANDBOX`，§3）。2026-12-13 在 GitHub 的运行器上照它的步骤跑过：通过，约 6 分钟；去掉沙箱放行解析器目录的那一条时失败（[40](40-testing.md) §4）。作为 `platform` 的作业在 PR 上还没跑过：**未验证**。
- `tutorials` 作业跑 `make tutorials`：像新来的开发者那样，从空的主目录、`PATH` 上有 `kario` 开始，把 [35](35-quickstart.md) 的快速上手、[34](34-app-tutorial.md) 的便签应用、[22](22-developer-api.md) §10 的脚本和 §9.2 的命令走一遍（`cmd/kario/tutorial_test.go`）：每个命令块在 bash 里跑，标题是文件路径的块写进那个文件（34 的 TypeScript 按它 §2 说的并进去），输出块要和打出来的对得上（数字和主目录除外）。34 的每一步之后，读者的应用要通过示例里到这一步为止的用例，最后它的 `src/main.ts` 就是示例的。22 §9.2 用的密钥和证书由测试先用开发商店做好放进主目录，新建、构建、两种打包都要跑出东西来（`TestDocs22Commands`）。要终端、调试器、Cursor、真商店或数据线上的手机（`kario device`，还有没有手机带来的崩溃记录时的 `kario symbolize`）的不跑，日志里写着（`KARIO-TUTORIAL: not run, …`）。22 §12 的 Go 代码放进读者自己的模块里，照 35 §3.2 用这棵树的 kario，要编得过、`go vet` 通过（`TestDocs22Code`；同样的代码多调一个 `pkg` 没有的函数就通不过，测试也查这个）；中文版和英文版的代码块要一样，注释除外。`go` 作业的包里有 `cmd/kario` 时也跑这些测试，但那里没有 phone-shell、phone-paint、C SDK 的库和本机商店，要它们的步骤跳过；这里先编好（`build paint`，带 `KARIO_PREBUILT_REQUIRED=1`），缺了就失败，不跳过。教程、SDK、`kario`、它照着走的示例、商店或 `tools/prebuilt` 改了时跑（`scripts/ci-plan.py` 的 `TUTORIALS`，§3）。构建主机上（2026-12-18，48 核）`make build paint` 114 秒，三个测试约 40 秒；GitHub 的运行器上（经 kario-ci，2026-12-18）`make paint && make tutorials` 通过，267 秒，三个测试 40 秒。作为 `platform` 的作业在 PR 上还没跑过：**未验证**。

## 3. 改了什么，跑什么

| 改动 | 跑什么 |
|------|--------|
| 只有文档（`docs/`、`*.md`、`LICENSE`、问题模板 `.github/ISSUE_TEMPLATE/`、发布密钥的 `allowed_signers`） | 只有 `checks` 和 `libfuzzer-replay`（这两个每次都跑）；`docs/22-developer-api.md` 和 `docs/23-renderer-protocol.md` 由 `shell` 的测试读，改它们还跑 `go test ./shell`；`docs/40-testing.md` 由 `factory` 的测试读（核对报告的字段），改它还跑 `go test ./factory`；`docs/22`、`docs/34`、`docs/35` 是教程，改它们还跑 tutorials（下面） |
| Go 源码 | go（Shell 包以外的包；只有 Shell 包时不跑），其中有 Shell 包时还有 go-shell，有 `RACE_PKGS` 里的包时还有 race（其中 Shell 包以外的在 `-race` 下）、有 Shell 包时还有 race-shell，有 `jsrt` 包时还有 jsrt-sanitize：改到的包和所有依赖它的包（`go list` 的导入图，测试里的导入也算）；包在 `make build` 链接的程序里时，还有 selftest、cts、pixel、`shell` 的端到端测试和 `tools/covflush` 的测试（每个程序在覆盖率构建里都边跑边写计数，[40](40-testing.md) §7） |
| 只有 `_test.go` 或 `testdata/` | 那个包的测试 |
| `make build` 装进系统的文件：`apps/`、`examples/`、`web/`、`icons/`、`profile.d/`、`bench/`、`brand.json`、`audio/testdata/`，以及包嵌入的文件 | selftest、cts、pixel、`go test ./shell`，和读这些文件的包的测试 |
| `jsrt/src/`（kario-jsrt 的 C 源码），和 `make jsrt` 打在 QuickJS-ng 上的补丁（`yocto/meta-phone/recipes-phone/quickjs/files/kario-debugger.patch`） | go（先 `make jsrt`，它的测试不许跳过）、jsrt-sanitize、selftest、cts、pixel |
| `sdk/ts/node/`、`jsrt/`、`cmd/kario/` 下的任何文件，Go 源码也算，和 `sdk/ts/embed.go`、`sdk/c/include/kario_native.h`（Node 运行时，写出它、编它的插件的文件，起它的测试） | 别的行说的之外，还有 node-newest（Node 运行时的测试在 Node 24 上，§2） |
| `docs/22-developer-api.md`、`docs/34-app-tutorial.md`、`docs/35-quickstart.md` 和它们的英文版，`sdk/`、`cmd/kario/`、`examples/karioui-notes/`、`examples/gems/`、`cmd/phone-storesrv/`、`cmd/phone-pkg/`、`appstore/`、`pkg/`、`tools/prebuilt/` 下的任何文件，Go 源码也算（教程和它们跑的东西） | 别的行说的之外，还有 tutorials（`make tutorials`，§2） |
| `telephonyd/` | telephonyd（构建、单元测试和 `android-radio` 后端的 `make radio-selftest`）；`src/` 还有 selftest、cts、pixel；ModemManager 后端的文件（`src/mm*`、`src/apn*`、`src/backend*`、`src/modem*`、`test/mock_mm.py`、`test/mm_test.py`、`test/Containerfile`、`CMakeLists.txt`、`apns.json`）还有 mm（`make mm-selftest`，在 Podman 里） |
| `sdk/c/` | capi、selftest、cts、pixel |
| `webview/`（网页视图和它的两个容器）、`cmd/phone-sandbox/`、`programs/sandboxcmd/`、`sandbox/`、`shell/sandbox*.go`、`shell/webview.go`、`shell/websandbox_test.go`，Go 源码也算 | 别的行说的之外，还有 web-sandbox（`make web-sandbox-test`，在 Podman 里，内核要有 Landlock，§2） |
| `paint/` | paint（clippy、`cargo test`，装上设备的 Noto Sans CJK 和 Mesa 的 EGL、GLES 2（llvmpipe）：有测试因为没有字体或 GPU 而跳过（「no fonts: skipped」「no GPU (…): skipped」）就失败，[40](40-testing.md) §4）和 pixel；`Cargo.lock` 还有 yocto（配方的 crate 清单）；`src/canvas.rs`、`src/design.rs`、`src/gesture.rs` 由 `shell` 的测试读，还跑 `go test ./shell` |
| `gui/` | gui（clippy、构建、`cargo test`）；`Cargo.lock` 还有 yocto |
| TypeScript：`sdk/ts/`、`ide/`、有 `tsconfig.json` 的目录 | ts（Kario Studio 的 `npm test`，每个 TypeScript 工程 `tsc -p`） |
| `sku/`、`tools/sku.py`、`tools/sku_test.py`、`tools/kernel-src.py`、`tools/slots_test.py`、`tools/phone-chroot/`、`tools/perf/`、`tools/android-compare/`（和它们的测试）、`yocto/meta-phone/conf/machine/` | sku（`make sku-check`，先按固定的提交取 kario-bsp，§11，和 QEMU 内核的 linux-yocto 树里检查要读的文件，[24](24-sku-framework.md) §2）；`tools/sku.py` 还跑 `factory` 的测试（它的检查项要和 `sku.py` 的一致） |
| `yocto/kas/phone-fajita.yml`（固定 kario-bsp 的提交） | yocto 和 sku |
| `camerad/`（phone-camerad 的 C++ 源码） | `camerad` 包的测试（它们编出 phone-camerad） |
| `bench/bench.py`、`shell/testdata/snapshots/text/bar-qwerty/` | 别的行说的之外，还有 yocto（`yocto/qemu-console-test.py` 按文本基线里的画面驱动 `bench.py` 的语义路线） |
| `yocto/` | yocto：`scripts/yocto-check.py`（配方在 `layer.conf` 找得到的地方、许可字段、本层的类、crate 清单、`GO_INSTALL` 点名的 Go 包不只有测试、Go 程序放进 `${PN}` 以外的包时那个包的 `INSANE_SKIP` 有 `ldflags`（`--layer` 也查；包列表由 Python 生成时只警告）、kas 文件、配方的 `S` 指向源码解开的地方、配置里包的运行依赖只用 `:remove` 去掉、单元和 drop-in 的 `ConditionPathExists` 指的 `/usr/share/phone/services/` 标记是 phone-services 会留的（`--layer` 也查）、镜像运行的脚本和单元只用镜像的 busybox 认的 `head -n N`（`--layer` 也查）、Python、shellcheck）、`yocto/bringup-awake-test.py`（调试期的唤醒锁只在电脑配上了调试用的 USB 设备时拿着，对着假的 sysfs）、`yocto/fajita-flash-test.py`（6T 的刷机、备份和恢复，对着模拟的手机）、`yocto/modsig-test.py`（镜像检查内核模块的签名）、`yocto/svcusers-test.py`（镜像检查每个服务能以自己的用户上系统总线，带 kario-bsp 的 q6voiced 和它的 udev 规则带起的单元；先 `make bsp-fetch`）、`yocto/gpu-check-test.py`（走 phone-paint GPU 路径的镜像有它的板子 GPU 的 Mesa 驱动）、`yocto/fw-check-test.py`（镜像检查：设备树的 `firmware-name` 点名的固件镜像里都有，对着这里编出来的设备树和根文件系统）、`yocto/initramfs-firmware-test.py`（内置的驱动从 initramfs 加载固件，6T 的 GPU 用 kario-bsp 的固件）、`yocto/verity-pad-test.py`（增量包垫到 dm-verity 的预读不伸进镜像，用 mksquashfs 做的包和照内核算的流式下载）、`yocto/super-test.py`（动态分区：`phone-lpmake.py` 写的 `super`，initramfs 从它建根槽的设备，[43](43-phone-partitions.md) §6）、`yocto/avb-test.py`（槽的 vbmeta 用层里的 avbtool 做、用它的 `verify_image` 验）、`yocto/ota-keys-test.py`（开发密钥一套要么整套做成、要么什么都不留，对着一个碰上磁盘满的 openssl）、`yocto/qemu-ota-delta-test.py`（跨版本更新测试给这棵树的标签，新加的文件也算改动，在临时仓库上）、`yocto/gui-compare-test.py`（两次 GUI 运行的截屏比对，在编出来的图上）、`yocto/qemu-gui-drive-test.py`（GUI 驱动脚本等慢渲染器的画面稳定，和它读 gui-console 转来的控制台文件，内核的行落在里面时拼回来，对着编出来的控制台和截屏）、`yocto/qemu-buttons-test.py`（自测要的按键和触摸从 QEMU 的监视器和 QMP 送进去，对着编出来的控制台和套接字）、`yocto/qemu-console-test.py`（QEMU 机器经控制台交出报告、结果和 PNG，内核的行落在中间，对着编出来的控制台）和 `yocto/btvirt-test.py`（模拟器的虚拟蓝牙控制器 btvirt 带上层里的 BlueZ 补丁，用 AddressSanitizer 跑；从 kernel.org 取 BlueZ 的源码包）、`yocto/mm-loc-unlock-test.py`（ModemManager 给定位引擎解锁的回调带上层里的补丁，用 AddressSanitizer 对着 GLib 和 libqmi 的替身跑；从 ModemManager 的仓库取 1.24.2 的 `src/mm-shared-qmi.c`）、`yocto/mm-sms-pdu-test.py`（ModemManager 给发出的短信做的 PDU 带上层里的补丁，`iconv_open` 只给镜像里 glibc 有的转换，逐字节核对；从 ModemManager 的仓库取 1.24.2 的短信和字符集的几个文件，要 GLib 的开发文件）、`yocto/mm-sms-test.py`（ModemManager 收短信的路径带上层里的补丁，同样跑；取 1.24.2 的 `src/mm-broadband-modem-qmi.c`）、`yocto/mm-cbm-test.py`（ModemManager 在 QMI 基带上收小区广播的路径，带上层里的补丁，同样跑；取 1.24.2 的 `src/mm-broadband-modem-qmi.c`）、`yocto/mm-call-match-test.py`（ModemManager 把基带报的通话对到它的通话上，带上层里的补丁，同样跑；取 1.24.2 的 `src/mm-iface-modem-voice.c`）、`yocto/mm-emergency-dial-test.py`（ModemManager 在 QMI 基带上拨号时哪些电话带呼叫类型「紧急」，带上层里的补丁，同样跑；取 1.24.2 的 `src/mm-call-qmi.c` 和 `src/mm-iface-modem-voice.c`），不构建镜像 |
| `Makefile`、`go.mod`、`go.sum`、`scripts/`、`.github/`（问题模板除外），或者规则不认识的文件 | 全部 |
| 手动运行 | 全部 |

规则在 `scripts/ci-plan.py` 的 `RULES` 表里。Go 测试读别的目录里的文件（比如 `shell` 读的两篇文档）时，表里要有一行；`scripts/ci_plan_test.py` 扫描 Go 测试里以 `../` 开头的路径，表里漏了就失败。Yocto 层的文件（`yocto/` 下的单元、udev 规则、配方、脚本）它还认从根目录写起的路径（`"yocto/meta-phone/..."`，由测试的辅助函数接在 `../..` 后面）和接在测试从 `..` 拼出的层目录后面的路径，通配符则查它匹配到的每个文件：只改其中一个，也得跑那个测试的包，不然就失败。发布会提交的文件（跟踪的，和没被忽略的未跟踪文件）里，根目录以下有规则不认识的，它也失败。

## 4. 门禁检查 pr-ok

计划不需要的作业被跳过。GitHub 把跳过的作业算作通过，因为前面的作业失败而被跳过的作业也一样，所以不能直接把各个作业设成必需的检查。`pr-ok` 依赖所有作业，总会运行，只有在下面三条都成立时才通过：

- 没有一个作业失败或被取消；
- `plan` 和 `checks` 成功了；
- 计划要的每个作业（`plan` 的输出 `jobs`）都成功了，而不是被跳过。

分支保护只要求 `pr-ok` 这一个检查（§8，**需要你本人**）。原来的 `test`、`docs` 作业已经没有了，还留在必需检查里的话，每个 PR 都会一直等着。

## 5. AI 评审报告

CI 通过以后，模型读一遍 PR，写一份参考报告，作为一条评论贴在 PR 上。它是 AI 生成的建议，不是维护者的决定。

- 什么时候跑：`platform` 在一个 PR 上通过（`pr-ok` 成功）之后，由 `workflow_run` 触发。维护者可以手动重新生成：Actions › ai-review › Run workflow，填 PR 号，需要时填更大的 token 预算。
- 不跑 PR 的代码：它在本仓库的上下文里跑（拿得到密钥，fork 的 PR 也一样），所以只检出默认分支的 `scripts/` 和 `.github/`，PR 的标题、描述、改动的文件、diff、每处改动前后 20 行（head 提交上的文件）都经 API 当作数据取。权限只有 `contents: read` 和 `pull-requests: write`。
- 找 PR：fork 的 PR 在事件里没有编号，依次按 fork 的 `owner:分支`、按提交、按搜索找，再核对 head 提交。
- 一个 PR 一条评论：评论里隐藏的 HTML 标记记着 head 提交；新的提交更新这条评论，这个提交已经有报告就不再生成。只认 `github-actions[bot]` 写的标记。草稿、已被新提交取代的运行、没通过的运行不评。
- 内容：六节——这个 PR 做什么；和现有代码怎么衔接（引用 `path:line`）；正确性和安全问题，按严重程度；测试覆盖了什么、缺什么；文档、翻译和约定；建议（merge / merge after changes / needs discussion），标明是 AI 的参考意见。用 `AI_REVIEW_LANG` 的语言写。评审依据 [.github/ai-review/rules.md](../.github/ai-review/rules.md) 和 `CONTRIBUTING.md`（都取默认分支的）。
- 防提示注入：PR 的内容放在带随机编号的分隔符之间，系统提示要模型不理会里面的任何指令；模型没有工具；它的回答只当文字贴出：去掉 @ 提及和 HTML 注释，限制长度，万一出现密钥就替换掉。
- 花费：生成的文件（`sdk/ts/ui.d.ts` 等）、vendor、锁文件、二进制只列文件名；每个文件的 diff 和上下文有上限；整个 diff 超过 token 预算时不调用模型，只贴一条说明。

| 名字 | 种类 | 默认 | 作用 |
|------|------|------|------|
| `AI_REVIEW_API_KEY` | 密钥（secret） | 无：没设就不贴报告，作业照样成功 | `AI_REVIEW_PROVIDER` 那家的 API 密钥 |
| `AI_REVIEW_PROVIDER` | 变量 | `deepseek` | 服务商：`deepseek`、`qwen`（阿里云百炼）、`kimi`（月之暗面）、`glm`（智谱）、`openai`、`anthropic`、`gemini`、`openrouter`；按它定地址、接口和默认模型（`deepseek-flash`、`qwen3.7-plus`、`kimi-k3`、`glm-5.3`、`chat-latest`、`claude-sonnet-5-5`、`gemini-flash-latest`；`openrouter` 没有默认，要设 `AI_REVIEW_MODEL`）。默认模型是 2026-11 各家推荐的名字 |
| `AI_REVIEW_BASE_URL` | 变量 | 服务商的地址 | 可选，换掉服务商的地址（自建的网关、别的区域），必须是 https |
| `AI_REVIEW_MODEL` | 变量 | 服务商的默认模型 | 可选，换一个模型 |
| `AI_REVIEW_LANG` | 变量 | `Simplified Chinese` | 报告的语言，用英文写语言名 |
| `AI_REVIEW_TOKEN_BUDGET` | 变量 | `60000` | 一次评审估算的 token 上限，超出只贴说明 |

## 6. 代码扫描（CodeQL）

- Go、JavaScript / TypeScript 和工作流本身（Actions）：PR 改到哪种语言就扫哪种（语言由 `ci-plan.py` 给出），手动运行时全扫。
- C / C++（telephonyd、C SDK、kario-jsrt 自己的源码）只在手动运行时扫：它要一次被跟踪的构建，不值得每个 PR 等；这些组件里处理不可信输入的解析器已经有模糊测试（`make fuzz`）。QuickJS-ng 在开始跟踪之前构建，结果里只有本仓库的代码。2026-11-17 在 GitHub 上手动跑过两次，C / C++ 的分析（GCC 14、C++23）都成功；第二次 CodeQL 报告扫了 19 个 C++ 文件里的 17 个、18 个 C 文件里的 12 个，没扫的是哪些、为什么**未验证**。
- 不扫：`vendor/`、`build/`、`node_modules`、`testdata/`（里面故意放了恶意输入）、生成的文件、Mermaid 的打包文件（[.github/codeql/codeql-config.yml](../.github/codeql/codeql-config.yml)）。
- 结果在 Security › Code scanning，也作为 PR 上的标注；`pr-ok` 不等它。要在仓库里打开代码扫描，用这个工作流（advanced setup），关掉 default setup（§8，**需要你本人**）。

## 7. 在自己机器上跑同样的检查

```bash
python3 scripts/ci-plan.py --base origin/main              # this branch, uncommitted changes included: what CI runs
python3 scripts/ci-plan.py --base origin/main --head HEAD  # the commits only
make vendor
python3 scripts/no-chinese.py && python3 scripts/i18n-check.py --strict zh-Hant --strict es && python3 scripts/const-check.py
python3 scripts/license-check.py && python3 scripts/docs-links.py docs && python3 scripts/docs-en-check.py && python3 scripts/docs-busybox-check.py
python3 scripts/binary-check.py && python3 scripts/statefile-check.py && python3 scripts/statedir-check.py
python3 tools/gomodinc.py --check yocto/meta-phone/recipes-phone/phone-fw phone-fw
python3 tools/cratelicenses.py --check paint yocto/meta-phone/recipes-phone/phone-paint phone-paint
python3 tools/cratelicenses.py --check --features kms gui yocto/meta-phone/recipes-phone/phone-gui phone-gui
python3 -m unittest scripts/ci_plan_test.py scripts/ai_review_test.py scripts/yocto_check_test.py \
    scripts/yocto_jobs_test.py scripts/doctor_test.py scripts/coverage_test.py scripts/binary_check_test.py \
    scripts/docs_links_test.py scripts/docs_busybox_check_test.py scripts/kario_bsp_test.py scripts/i18n_check_test.py scripts/statefile_check_test.py \
    scripts/statedir_check_test.py scripts/fuzz_go_test.py scripts/review_cgroup_test.py scripts/release_test.py \
    scripts/fetch_test.py scripts/cmake_copy_test.py tools/gomodinc_test.py tools/cratelicenses_test.py
python3 scripts/yocto-check.py
make fuzz-libfuzzer-replay LF_CC=clang-19 LF_CXX=clang++-19  # each libFuzzer target over its committed seeds
GITHUB_REPOSITORY=kario-os/kario python3 scripts/ai-review.py --pr <number> --dry-run  # the prompt, no model, no comment
```

`ci-plan.py` 的摘要列出每个要跑的方面在本机怎么跑（比如 `make selftest`、`go test` 加上包名、`make pixel-selftest`）。`make test` 仍然是全部的单元测试和检查。`--dry-run` 不需要密钥，不带 `GITHUB_TOKEN` 时用 GitHub 的匿名接口（有频率限制）。`make fuzz-libfuzzer-replay` 要 clang 和它的 libFuzzer 运行库：Debian / Ubuntu 上是 CI 装的 `clang-19 libclang-rt-19-dev llvm-19`；Fedora 上没有 `clang-19`，装 `clang compiler-rt llvm`，用 `LF_CC=clang LF_CXX=clang++`。2026-11-30 在干净的容器里（podman，Debian 13 和 Fedora 45，照 [35](35-quickstart.md) §0 装好工具）跑了上面每条命令（`ai-review.py --dry-run` 除外：要一个 PR 号）和 `make test` 除两条 `go test` 以外的每一行，都通过；那两条 `go test` 在容器里**未跑**。

## 8. 仓库要做的设置（需要你本人）

| 设置 | 在哪里 | 怎么设 |
|------|--------|--------|
| 只要求 `pr-ok` | Settings › Rules › Rulesets（或 Branches）› `main` | Require status checks to pass：`pr-ok`（来源 GitHub Actions）；去掉旧的 `test`、`pixel`、`gui`、`docs`、`dco` |
| fork 的工作流要批准 | Settings › Actions › General › Approval for running fork pull request workflows | 至少 first-time contributors；外部 PR 多时选 all outside collaborators（AI 报告只在 CI 通过后跑，这样也限住了花费） |
| token 默认只读 | Settings › Actions › General › Workflow permissions | Read repository contents and packages permissions（要写的工作流自己声明） |
| AI 评审报告 | Settings › Secrets and variables › Actions | 变量 `AI_REVIEW_PROVIDER` 和密钥 `AI_REVIEW_API_KEY`；别的变量可选（§5） |
| 代码扫描 | Settings › Code security › Code scanning | 用 `codeql.yml`（advanced setup），关掉 default setup |
| Issues | Settings › General › Features | 勾上 Issues（问题模板在 `.github/ISSUE_TEMPLATE/`，§12） |
| 私密漏洞报告 | Settings › Code security › Private vulnerability reporting | Enable（`SECURITY.md` 让人经它报告安全问题，§12） |

2026-11-29 经 GitHub 的接口查过：token 默认只读、fork 的工作流要批准（first-time contributors）、default setup 没开，已经是表里的样子；`main` 上还没有分支保护，也没有规则集，所以现在 `pr-ok` 还不是必需的检查；仓库里没有 AI 评审的变量和密钥（组织一级的看不到）。

## 9. 局限

- 按路径挑测试是近似的。Go 的部分来自导入图；测试在运行时读或执行的别处文件，靠 `ci-plan.py` 里的表，扫描只认得以 `../` 开头的路径，Yocto 层的文件另外认从根目录写起的、接在从 `..` 拼出的层目录后面的路径；测试运行时才用变量里的字符串拼出来的路径（一个目录接上列表里的文件名）它看不见。漏掉的由手动的全量运行接住（往 main 发布后跑一次）。
- PR 能改 `.github/` 和 `scripts/`，也就改了 CI 怎么评它自己。这类 PR 总是跑全部（只改问题模板的除外：CI 不读它们），AI 报告也会指出，但要维护者自己看这些改动。
- rustfmt 对 `paint/`、`gui/` 只警告；shellcheck 对已有的脚本只拦错误（它们现在有警告）。
- `mm` 作业从 Docker Hub 拉 `debian:trixie`，匿名拉取有频率限制；多数作业从 Ubuntu 的软件源装工具（`g++-14`、`clang-19`、`squashfs-tools`、`busybox` 等），连不上就失败（2026-11-29 dev 的 `yocto` 装 busybox 时）；镜像慢成涓流时 `scripts/ci-apt.sh` 截断它、换一个镜像再试（§2），可 12 分钟里哪个镜像都没下完时还是失败。
- 第三方工具只有 actionlint（按版本下载，核对 sha256）。`actions/*` 和 `github/codeql-action` 用主版本标签，和原来的工作流一样，没有钉到提交。
- 不在 CI 里：Yocto 镜像和 QEMU 里的测试、`web-selftest`、`gui-selftest`、`sdk/rust/kario-native` 自己的 `cargo test`（`jsrt` 的测试只构建它的示例模块），`make test` 跑的 `yocto/charger-generator-test.py`、`yocto/boot-console-test.py`、`yocto/selftest-plan-test.py`、`yocto/soak-boot-test.py`（`yocto` 作业没有它们）。变异的模糊测试（`make fuzz`、`make fuzz-libfuzzer`）只在手动触发的 `fuzz` 和每周的 `fuzz-weekly` 工作流里跑，PR 上的 libFuzzer 目标只把提交的种子跑一遍；`make coverage` 只在手动触发的 `coverage` 工作流里跑。
- AI 报告可能错，也可能漏；它只是给维护者的参考。

## 10. 分支：main 和 dev

- `main` 是在手机上测的那一版，真机测试（[39](39-oneplus-6t.md)）总是用它。它只收两样：修 bug 的改动；在 `dev` 上做完全套验证（[40](40-testing.md) §5：开发机的 `make test`、`make cts`、文本和像素自测，QEMU 两个镜像）以后提升上来的功能。
- `dev` 是新功能先进的地方，发布前同样跑全套验证。
- 两条分支都是一个提交、随项目替换。`make publish` 发布当前工作区所在的那一条（`scripts/publish.sh`），别的分支名它拒绝。它提交工作区里所有没被忽略的文件，所以 `scripts/binary-check.py`（§1）失败时它什么也不暂存、不推送：Settings 目录里 `go build` 留下的 `apps/settings/settings`（6.4 MB 的 x86-64 程序，当时 `.gitignore` 没写它）曾这样被发布到 main 和 dev；`.gitignore` 现在列出每个 Go 应用的这个程序。两条没有共同的历史，所以"合并"就是把改动搬到另一条上：bug 修复同时进 `main` 和 `dev`；功能验证过以后，整体或者按改动从 `dev` 提升到 `main`。
- 两条各用一个工作区（`git worktree`），互不打扰；CI 在发布后手动触发：`gh workflow run ci.yml --ref main`（或 `--ref dev`）。

## 11. kario 和 kario-bsp 一起改

6T 的机型、内核和固件（`meta-kario-sdm845`），QCM6490 手机的机型、内核的补丁和 Kario 的 ABL（`meta-kario-qcm6490`），还有高通的胶水（`meta-kario-qcom`）在公开的 [kario-bsp](https://github.com/kario-os/kario-bsp) 里（[24](24-sku-framework.md) §8.7.6）。kario 在两个 kas 文件里固定同一个提交：6T 的 `yocto/kas/phone-fajita.yml` 和 QCM6490 手机的 `yocto/kas/phone-qcm6490.yml`，各自 `repos.kario-bsp` 的 `tag: pin-<前 7 位>` 和 `commit:` 两行（[24](24-sku-framework.md) §8.7.6）。两个文件钉的不一样时 `scripts/kario-bsp.py layers`（下面的检查和测试经它拿层）拒绝，`scripts/kario_bsp_test.py` 也查。

- **只改 kario**：什么也不用多做。`make test`、`make sku-check` 和 CI 先 `make bsp-fetch`，把那个提交取进 `build/kario-bsp`，`tools/sku.py check` 和读那些配方的测试经 `KARIO_BSP_LAYERS` 用它的层（两个 kas 文件写的：`meta-kario-qcom`、`meta-kario-sdm845`、`meta-kario-qcm6490`）；取不到（固定的还是占位、网络不通、GitHub 上没有那个标签，或者标签在别的提交上）就失败，6T 和 QCM6490 手机的检查不会悄悄跳过。两种手机的镜像由 kas 按同一个提交取；构建前生成 SKU 的文件时（`make yocto-build` 里的 `sku-gen`），机型是 kario-bsp 的 SKU（6T 和 QCM6490 手机的，`tools/sku.py bsp`）每次也先这样取，和 `make sku` 一样，生成的文件就不随以前取没取过变（[24](24-sku-framework.md) §8.7.1）；QEMU 和 `kario-qcom` 的 SKU 用不到它，不联网。
- **两个一起改**：把 kario-bsp 检出在 kario 旁边，给 `KARIO_BSP`；构建再加上 `yocto/kas/local-bsp.yml`（两个 kas 文件都用它），kas-container 里它挂在 `/kario-bsp`：

```bash
git clone https://github.com/kario-os/kario-bsp ../kario-bsp
make test KARIO_BSP=../kario-bsp
make yocto-build WORK=$HOME/yocto/fajita-work KASFILE=yocto/kas/phone-fajita.yml SKU=oneplus-fajita-t9 \
    KARIO_BSP=../kario-bsp KASEXTRA=yocto/kas/local-bsp.yml
make yocto-build WORK=$HOME/yocto/qcm6490-work SKU=ref-t9-qcm6490-4g \
    KARIO_BSP=../kario-bsp KASEXTRA=yocto/kas/local-bsp.yml   # the board file picks phone-qcm6490.yml
make -C ../kario-bsp test KARIO=$PWD   # its layer checks, yocto-check on its layers, sku.py check
```

- **合进去的顺序**：先合 kario-bsp 的 PR、发布，发布时马上给新的提交打标签 `pin-<前 7 位>` 并推到 GitHub，再在 kario 的 PR 里改固定的：`python3 scripts/kario-bsp.py repin <它的提交>`（先查 GitHub 上的标签，再在两个 kas 文件里各写 `tag:`、`commit:` 两行）。kario-bsp 自己的 CI（工作流 `bsp`，PR 和手动）检出固定了这个提交的 kario 分支，先 `dev` 再 `main`（PR 检出 `dev`，手动时可填别的），跑 `make test KARIO=kario`；它的测试读 kario 的文件，所以发布后手动跑它要等 kario 改了固定的那次发布之后：在那之前 kario 的 `dev` 还固定着上一个提交，可能还没有新提交的测试要读的东西（2026-12-08、12-09 的 3 次运行都因此失败：`tests/tune-test.py` 读 kario 的 `tune-kryo385.inc`，kario 的 `dev` 12-12 才有）。还没有 kario 分支固定这个提交时，工作流给出警告，照旧用 kario 的 `dev`。kario-bsp 现在每次发布是一个新的根提交（`scripts/publish.sh`），旧的提交 main 上就没有了，只留在它的标签上，所以它每发布一次都要打标签、改固定的。
- kario-bsp 里不放二进制，也不放保密的材料（厂商按保密协议给的、标着保密的）；它的 `make test` 查这些（`scripts/layer_check.py`）。闭源的部件进那家厂商私有的 BSP 仓库，文件进制品库（[24](24-sku-framework.md) §8）。

## 12. 发布版本

> 状态：工作流的三步（检查输入、构建、发布）在 `scripts/release_test.py` 里对着假的程序跑过，README 里检查发布的两行命令对着测试里签的文件跑过（2026-12-16，构建机）；同一天在构建机上真的 `make build` 以后照工作流把 `kario` 放进包，从解开的包里跑了 `kario device bugreport`（对着假的 ssh，写出了 zip）。整个工作流在 GitHub 上**未验证**（还没发过版本）；发布密钥 2026-12-19 做好了，公钥在 `allowed_signers`，还没有用它签过发布（**未验证**）；问题表单和私密漏洞报告在 GitHub 上**未验证**（要负责人打开，§8）。

- **工作流 `release`**：Actions › release › Run workflow。`version` 是不带 `v` 的版本号（`0.6.0`，标签 `v0.6.0`）。`draft` 和 `prerelease` 默认勾上：建出来的是草稿，只有维护者看得见，在发布页上点 Publish release 才公开（标签还不存在时也在那时才打在运行的提交上），并标为预发布。`notes` 是运行的提交的树里的一个文件（比如 `docs/releases/0.6.0.md`），空着就用 GitHub 生成的说明。版本号不是"数字.数字.数字"（可以带 `-rc.1` 这样的后缀），或者 `notes` 不是树里的文件时，它在构建之前就失败。
- **它附上的文件**：x86-64 Linux 的平台 `kario-<版本>-linux-amd64.tar.gz`（`make build` 的 `build/usr`；`make build` 把 `kario` 命令留在 `build/bin`，工作流把它也放进包的 `usr/bin/`：用户收日志要用 `kario device bugreport`，[27](27-usb-typec.md) §4，它只要旁边有 `ssh`；包里的程序在 Ubuntu 24.04 上构建，要 glibc 2.34 或更新，2026-12-16 按 `kario` 的符号查过）、`phone-paint-<版本>-linux-amd64.tar.gz` 和文档 `kario-docs-<版本>.zip`。设备的镜像要 Yocto 的构建机，不由它构建：要附的话在草稿上用 `gh release upload v<版本> <文件>` 加上去（0.6.0 不附镜像：一加 6T 的镜像由用的人照发布说明自己构建，[39](39-oneplus-6t.md) §4、§10）。
- **校验和与签名**：文件都上传以后、公开以前，把草稿的文件都下载到一个目录，`sha256sum <所有文件> > SHA256SUMS`；负责人用发布密钥签名，`ssh-keygen -Y sign -f <密钥> -n file SHA256SUMS` 写出 `SHA256SUMS.sig`；两个都上传。用户的检查见 README 的"发布版本"：先 `ssh-keygen -Y verify`，再 `sha256sum -c`。`scripts/release_test.py` 用测试里现做的密钥，照 README 里的那两行命令验一遍，改过的文件和改过的 `SHA256SUMS` 都要验不过。
- **发布密钥**（负责人做，2026-12-19 做好）：OpenSSH 的 ed25519 密钥（或硬件密钥的 `sk-ssh-ed25519@openssh.com`），离线生成、离线保管，不进 git，只在负责人的电脑上签名，私钥从不到构建机上。公钥是一行 `release@kario-os ssh-ed25519 AAAA…`，在仓库根目录的 `allowed_signers`（`ssh-keygen -Y verify -f` 读的格式），经一次普通的提交进来，`scripts/release_test.py` 查这一行的格式。每个发布都附 `SHA256SUMS` 和 `SHA256SUMS.sig`，发布说明里写怎样验（README 的"发布版本"）。
- **报告问题**：issue 用 `.github/ISSUE_TEMPLATE/bug_report.yml` 的表单（发布版本、在哪里、型号、步骤、期望的、实际的、日志，和不要贴 IMEI、序列号、电话号码的提醒）；`config.yml` 把安全问题引到 `SECURITY.md`，它让人经 GitHub 的私密漏洞报告私下报告，范围是平台、镜像和刷机脚本。Issues 和私密漏洞报告都要负责人在仓库的设置里打开（§8）。表单和 `config.yml` 只用英文：`scripts/no-chinese.py` 把 `.yml` 当作代码。
