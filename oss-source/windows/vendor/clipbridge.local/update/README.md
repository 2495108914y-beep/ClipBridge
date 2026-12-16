# 剪桥在线更新原型 · CBU1

这是可复现的签名清单与双端校验实现，**未写入当前剪桥，未连接任何真实发布站，不是可用的线上更新通道**。只有测试材料跑过；本原型不启动安装器或替换当前程序。剪贴板局域网通道和在线更新完全独立。

## 生产发布：公开内容只有更新所需的最小信息

需要一个长期可用的 HTTPS 静态站（本版只接受**编译固定**的同源及可选单个仓库名路径前缀，不跟随任何重定向）。例如固定发布源名为 `https://updates.example.com` 时：

| 路径 | 内容 |
|---|---|
| `/updates/stable/windows-x64.cbu` | 对应 Windows 的当前签名清单 |
| `/updates/stable/android.cbu` | 对应安卓的当前签名清单 |
| `/releases/stable/1070000/ClipBridge-Windows-x64.exe` | 原 Windows 安装/便携文件 |
| `/releases/stable/1070000/ClipBridge-Android.apk` | 原安卓 APK |

**不公开源代码、私钥、密码、签名库、调试产物和测试包。** 两份小清单只是客户端下载所需的版本、大小和摘要信息；内置验签公钥不是可用来签更新的私钥，无需在站点单独上传。使能 GitHub Releases 等托管如果会产生资产重定向，应另做明确定义的 adapter：限制固定仓库/路径和少量 HTTPS 允许的跳转主机、仍验签验哈希、不要转发凭据。当前实现在收到 3xx 时失败，不尝试放宽。

### 首选托管：独立发布仓库的 GitHub Project Pages

GitHub Project Pages 的默认基址为 `https://<owner>.github.io/<repository>`。选择独立的发布仓库，例如 `clipbridge`；把这个准确的基址（可带一个尾部斜线）编译进双端。所有请求都追加其后，例如 `https://<owner>.github.io/clipbridge/updates/stable/android.cbu`。固定仅接受一段由字母、数字、点、下划线或连字符组成的仓库名；不能用隐藏的编码字符、查询参数、../、登录信息、多个路径段或不可信配置里的动态地址。遇到错误或跳转就保持现版。不要把 `github.com/…/releases` 的跳转链接用作 CBU1 的下载源。

发布目录只留一个空的 `.nojekyll`、仅放下载链接的 `index.html`、两个签名清单和按 build 编号保存的安装文件。使用 Pages 的发布分支/目录或部署产物来公开这些文件；应用源码继续留在私有工作区，签名私钥不进 GitHub、CI 日志或安装包。GitHub Pages 的已发布站点上限 1 GB，月带宽软上限 100 GB；如果分发规模超过限额，再迁移到合适的同源静态托管。没有 GitHub 登录、仓库变更或部署动作由本原型执行。

依据：[GitHub Project Pages 默认 URL](https://docs.github.com/en/pages/getting-started-with-github-pages/what-is-github-pages)、[用 .nojekyll 原样发布](https://docs.github.com/en/pages/getting-started-with-github-pages/creating-a-github-pages-site)、[Pages 配额](https://docs.github.com/en/pages/getting-started-with-github-pages/github-pages-limits)。

正式上线需要：固定发布域名、独立离线 P-256 发布私钥和已审查公钥、两端已定的版本号规则、Android **原 APK 签名**。用户装一次含更新功能的正式版本，此后才可由应用查更新。无需修改现有配对信息。发布端先上传全新的版本化安装包，回查签名、字节和哈希；最后才原子替换签过的 `.cbu`，不能在同一 build 下换安装包。

## 可选国内 HTTPS 镜像

### 1.7.1 快捷预填

更新设置可预填两个经核对的固定路径。点击预填只填写地址，不启动联网，也不切换原来的下载偏好；仍需主动开启“首选镜像”并保存。GitHub Pages 主站依然是默认。

* **GH-Proxy.org（第三方加速）**：https://gh-proxy.org/https://raw.githubusercontent.com/2495108914y-beep/ClipBridge/main/docs 。第三方只能收到 ClipBridge 公开文件的匿名下载请求，通常仍会看到访问 IP 和公开文件名。结合 [服务商公开使用说明](https://gh-proxy.com/en/docs/github-accelerator)，发布前以 HTTPS 直连测试两份签名清单和两份安装包，均 200、无跳转且与官方文件逐字节一致。测试不是国内速度保证。
* **GitHub Raw（官方备用）**：https://raw.githubusercontent.com/2495108914y-beep/ClipBridge/main/docs 。同一 GitHub 发布仓库的公开文件，不属于国内第三方加速。发布前四个文件同样测试通过。
* jsDelivr 不列入：实际 Windows EXE 请求返回 403；仍可能在其他项目可用，不据此推荐给剪桥。本版不在第三方之间自动切换。

这两项不是通用代理模板。固定绑定 Pages 的公开项目、目标文件名和 build 路径，不支持填其他仓库或远端目标。输入中一般的 /https://… 多段 URL 仍拒绝；内置预设只允许逐字匹配上面两名地址（可附一个尾斜线）。下载继续使用应用内置的同一发布公钥和共用反降级记录，无跳转或授权、不会放宽镜像校验策略。

默认“直接官方”：仅检查编译固定的 GitHub Pages，同一个已安装版本/已验证最高 build 与 SHA-256 用于所有来源。想提速时，用户可选择“首选镜像”，明确填写运营者信任的一处 HTTPS 静态站；该站**原样同步**官方同一套 CBU1 和按 build 存储的安装包，不另签、不改包、不替客户端挑版本。镜像地址限制为 DNS 域名、标准 443（可省略）、可选单个固定项目目录；不接受 HTTP、IP、单标签、常见保留/内网后缀、用户口令、额外路径、编码路径及查询。不配置或不开镜像就完全不请求它。不使用任何内置加速代理，不附带登录、Cookie、剪贴板或配对信息；两端仍按系统信任链及域名严格校验 HTTPS。域名格式检查不是对 DNS 路由的保证；公开镜像仍会看到常规连接信息，例如 IP 和请求的更新文件名。

| 路线 | 清单检查 | 安装文件下载 |
|---|---|---|
| 直接官方（默认） | 只访问官方 | 只访问官方 |
| 首选镜像（手动开启） | 先访问镜像；仅暂不可用时尝试官方一次 | 始终先取本次验过清单的来源；镜像暂不可用时才尝试官方，不从官方跳回镜像 |
 
“暂不可用”明确指**收到 HTTP 200 之前**的 DNS/连接临时故障、连接超时，或 HTTP 404/410（缺文件）、408/429/500/502/503/504。TLS/证书异常、跳转、401/403、用户取消、畸形/过期/回退清单、已经 200 的内容中断/截短、签名或哈希不符都**直接报错，不换源**。回退下载不重新取清单，必须仍是清单授权的同一 build、精确长度和 SHA-256。UI 应标明本次“清单来自”和“文件来自”哪个来源。当镜像未同步或故障时，优先核对签名/版本与官方，而不是忽略校验继续装。

镜像不加速 GitHub 网页操作，只直接承载上述安装文件。先在正式发布源验证两份文件/清单；镜像按“先完整上传新 build 文件、复核 SHA-256、最后替换签好的元数据”顺序同步。未签名或 metadata 已过期时均不安装。若镜像未配置或未主动开启，保持直接官方；1.7.1 提供可预填地址而不是自动选择镜像，也没有国内网络测速保证。

## 规范和保护

严格 ASCII，无 BOM、CR、前后空格、重复/额外字段或行。总长至多 2048 字节。固定顺序：

```text
CBU1
product=clipbridge
track=stable
target=windows-x64
version=1.7.0
build=1070000
published=1799999400
expires=1800086400
size=123456
sha256=<64 个小写十六进制字符>
sig=<无填充 base64url 的 DER ECDSA 签名>
```

上面的值仅展示格式，**不是发布用清单**。换行一律 LF，含最后一行。签名内容从 `CBU1` 开始，到 `sha256=…` 行末 LF 为止；最后的 `sig` 行不在签名内容内。算法为 NIST P-256 + SHA-256，签名为 ASN.1 DER；公钥为 SPKI 发布公钥。切勿签入当前示例私钥：测试每次生成不同密钥且仅在临时目录存放。

* 版本号 `x.y.z` 仅显示；比较采用已签名、正整数的单调 build，最大 2,100,000,000，平台各自比较。本机已安装版本与已安全保存/接受的最高 build + 包 SHA-256 共同拦截降级。同一个 build 换包被拒，续签同一包的清单允许。同版本不重复安装。出现坏更新时发布更高 build 的修正版，不用回滚编号。
* 发布和过期用 UTC Unix 秒，最长有效 14 天；发布可比本机时间提前至多 5 分钟。过期后查更新报错、继续使用现有程序。可靠上线应在元数据过期前重签，系统时钟错误要提示。签名不能阻止服务商短时隐藏新版本，最高 build 与 TTL 用于缩短回放窗口。
* 验固定公钥后才接受元数据。用签过的目标/build 拼定长下载路径，不信网络返回的任意 URL、HTML、跨域、内容编码或跳转；不附带剪贴板数据、配对凭证或登录 Cookie。Windows 体积上限 128 MiB，安卓 64 MiB，限制读取时长。下载到私有随机临时文件，核精确长度和 SHA-256；不符清理，验证后仍不执行。
* 用户确认安装前重新验证清单、APK/EXE 和已安装版本。保留已正式确认的最高 build 和对应 hash，使用应用私有目录的原子存储；本原型只实现受验证的状态结构，并不写用户数据。安装失败保留当前应用，保留错误提示与安全重试。不要从待升级文件自荐公钥，不能把 TLS 证书或 APK 签名代替清单签名。
* 安卓侧再次核包名、APK 的 versionCode、当前应用签名，并启动 Android 自带的安装确认；不能替用户打开来源授权，也不静默安装。Windows 生产集成可先在私有目录暂存，向用户展示已验证版本，只有显式确认才启动受控替换流程；当前进程、回退备份、异常重启和锁文件均属于另写的安装层，本原型不实现。低权限磁盘、代理和真实系统安装需要另做真机验证。
* 发布密钥需要离线备份。未来要换钥，先通过仍可信旧渠道发内置新公钥的新版本；如果旧钥泄漏而客户端还没接到新信任根，应通过已验证渠道手动重新引导，不能信旧钥发的“换钥”通知。

## 可复现实测

需要 Go ≥1.22、JDK 21（代码以 Java 8 语言/API 26 为基线）、OpenSSL、Python 3 和 Bash。

```sh
./tests/verify.sh
```

测试会生成一次性 P-256 私钥和回环 TLS 测试证书，只在系统临时目录使用，结束清理。Go 与 JVM 对两种目标验证同一份由 OpenSSL 签署的合成清单，各自检查包完整性、降级、过期和冲突；还对 Go 与 JVM 的回环 HTTPS 小站验证同源成功、固定仓库前缀、拒绝跳转（包括同主越出仓库）、数据篡改时清理临时文件，以及 JVM 的共享 cookie 处理器拦截与连接前取消。镜像联测用本地两条独立路径观察实际请求顺序，涵盖镜像可用、明确缺失单向回官方、拒绝 200 后截断及信任失败。Android 页面取消任务时对工作线程设中断位；读取在检查中断或到达有限网络超时后退出，不继续安装。没有连接真实托管站，没有操作真实 APK/EXE，没有测试生产签名、系统安装或强制更新。

接口：Go `NewSource.Check/Stage`、`Verify/CheckArtifact` 与开发 CLI `cmd/cbucheck`；安卓共享 `app.clipbridge.update.ClipBridgeUpdate`，`Source.check/stage` 和 `verifyArtifact`。开发 CLI 的可选公钥参数与测试时钟用于可复现夹具，正式应用不可直接暴露这两个替换安全策略的参数。

参考：[Android 应用签名与继承升级](https://developer.android.com/studio/publish/app-signing.html)、[Android PackageInstaller 的用户交互策略](https://developer.android.com/reference/android/content/pm/PackageInstaller.SessionParams)。
