# 安全政策 · Security policy

中文在前，英文在后，两者内容相同，以中文为准。The Chinese text comes first and the English one after it; they say the same, and the Chinese text is authoritative.

## 中文

### 怎么报告

安全问题不要写在公开的 issue、PR 或讨论里，经 GitHub 的私密漏洞报告（private vulnerability reporting）私下报告：在仓库的 **Security** 页点 **Report a vulnerability**（[直接打开](https://github.com/kario-os/kario/security/advisories/new)）。报告只有你和维护者看得见；修复和公告（GitHub Security Advisory）也在那里商量，准备好了才公开。

看不到这个按钮（这项功能还没打开）时，开一个 issue，只写"有一个安全问题要私下报告"，不写任何细节，等维护者回复。

请写上：

- 发布版本（手机上 设置 › 关于本机 › 版本）或你构建的提交；
- 在哪里：一加 6T（型号）、QEMU，还是开发机；
- 问题是什么、能造成什么后果、怎么复现（步骤，或一个概念验证）；
- 你打算什么时候公开，如果有这个打算。

### 范围

在范围内：

- **平台**：这个仓库里的代码：Shell、系统服务、SDK、系统应用、telephonyd、渲染器 phone-paint、kario-jsrt、开发机上的 `kario` 命令、Yocto 层 `meta-phone`；
- **镜像**：发布的启动镜像和系统镜像，连同其中别的项目的软件选的版本和配置（比如镜像带着一个有已知漏洞的版本），6T 的板级支持（[kario-bsp](https://github.com/kario-os/kario-bsp)）也算；
- **刷机脚本**：`yocto/fajita-flash.sh` 和 `yocto/` 下别的刷机、备份、恢复脚本；
- **发布本身**：`release` 工作流，发布的校验和与签名（怎么检查见 [README](https://github.com/kario-os/kario/blob/main/README.md) 的"发布版本"）。

发布说明里写明了的限制不算漏洞：bootloader 是解锁的，6T 上的数据没有加密，开发镜像的 root 没有密码，应用商店、Kario 账号和推送是模拟的。别的项目自己的漏洞（Linux、ModemManager、WebKit 等）请报给那个项目；Kario 的镜像因此受影响时也告诉我们。6T 的闭源固件和 OnePlus 的 bootloader 我们改不了。

### 不要发出来的信息

公开的 issue 和私密报告里都不要贴 IMEI、序列号、电话号码、SIM 卡号（ICCID、IMSI）：我们用不着它们。日志、截图和照片发出前先遮掉或删掉这些。`kario device bugreport` 的 zip 不收消息、联系人、照片和密钥（zip 里的 README.txt 写了它收了什么），发出前也看一遍。

### 支持的版本

只修最新的发布和 `main` 分支。6T 上没有在线更新：修复在下一个发布里，要重新刷机。

## English

### How to report

Do not put a security problem in a public issue, pull request or discussion. Report it privately through GitHub's private vulnerability reporting: on the repository's **Security** tab, **Report a vulnerability** ([open it directly](https://github.com/kario-os/kario/security/advisories/new)). Only you and the maintainers see the report; the fix and the advisory (a GitHub Security Advisory) are worked out there too, and made public when they are ready.

If the button is not there (the feature is not on yet), open an issue that says only "I have a security problem to report privately", with no details, and wait for a maintainer's answer.

Please give:

- the release (on the phone: Settings › About phone › Version) or the commit you built;
- where: a OnePlus 6T (its model), QEMU, or a development machine;
- what the problem is, what it lets someone do, and how to reproduce it (steps, or a proof of concept);
- when you mean to make it public, if you do.

### Scope

In scope:

- **The platform**: the code of this repository: the Shell, the system services, the SDK, the system apps, telephonyd, the renderer phone-paint, kario-jsrt, the `kario` command for the development machine, the Yocto layer `meta-phone`;
- **The images**: a release's boot and system images, with the versions and configuration they choose of other projects' software (an image carrying a version with a known vulnerability, say); the 6T's board support ([kario-bsp](https://github.com/kario-os/kario-bsp)) counts too;
- **The flash scripts**: `yocto/fajita-flash.sh` and the other scripts under `yocto/` that flash, back up or restore;
- **The release itself**: the `release` workflow, a release's checksums and signature (how to check them: "Releases" in the [README](https://github.com/kario-os/kario/blob/main/README.en.md)).

The limits the release notes state are not vulnerabilities: the bootloader is unlocked, the data on a 6T is not encrypted, root on a development image has no password, and the app store, the Kario account and push messages are simulated. A vulnerability of another project itself (Linux, ModemManager, WebKit and so on) goes to that project; tell us too when it affects Kario's images. The 6T's closed firmware and OnePlus's bootloader are not ours to change.

### What never to post

Never post an IMEI, a serial number, a phone number or a SIM card's numbers (ICCID, IMSI), in a public issue or in a private report: we do not need them. Cover or cut them out of logs, screenshots and photos before you send them. The zip of `kario device bugreport` takes no messages, contacts, photos or keys (its README.txt says what it holds); look through it before you send it all the same.

### Supported versions

Only the latest release and the `main` branch get fixes. A 6T has no updates over the air: a fix comes in the next release, which is flashed again.
