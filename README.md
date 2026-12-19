# officeconvert

把办公文档转成别的格式：旧的二进制 Office 格式、WPS、ODF、RTF 转成 OOXML（docx、xlsx、pptx），OOXML 与上面这些格式转成 PDF。只做转换；“读旧格式”是这里的转换加 [office](https://github.com/ZhijieGears/office) 的读取，由调用方组合。

| 操作 | 做什么 |
| --- | --- |
| `toOoxml`（`POST /ooxml`） | doc、xls、ppt（含 Word 6/95、Excel 2–95）、WPS 的 wps、et、dps、ODF（odt、ods、odp，打包的与单个 XML 的，文档与模板）、RTF → 文字处理的成 docx，表格的成 xlsx，演示的成 pptx |
| `toPdf`（`POST /pdf`） | OOXML（含启用宏的与模板）与 `toOoxml` 收的全部格式 → PDF；`pdf_a` 选 PDF/A-1b、-2b、-3b |

输入、输出、错误与每项限制以契约 [`contract/openapi.yaml`](contract/openapi.yaml) 为准。

- **一批、每个文件一个结果**：请求里一批最多 10 个文件，按顺序每个文件一个结果；转不了的文件是正常的结果（`problems`，不带文件），只有整个请求处理不了才是错误。
- **两类错误**：可以重试的是 `gear.timeout`（调用方的时间预算用完）与 `officeconvert.unavailable`（转换服务的地址都连不上）；不会变的是 `gear.invalid_request`。
- **大文件现在怎样进来**：文件以 base64 放在 JSON 里，每个最多 100 MiB（配置 `limits.file_bytes`，默认 50 MiB）。改成只传文件存储的引用，与 dataprep 的第 2 个未决问题是同一件事，等维护者定。
- **加密的文件**：加了密的 ODF 与 OOXML 给了密码就用它打开；没有密码或密码不对是 `encrypted`。Office 的默认密码 VelvetSweatshop 加密的文件不用给密码也能打开，所以加密的文件都先试一次。加了密的 Word、Excel、PowerPoint 97–2003 文件只有默认密码的打得开：LibreOfficeKit 26.8.3 一问这几种格式的密码，整个进程就退出（“Unspecified Application Error”），所以转换服务不问、按批处理方式加载，给了密码的也是 `encrypted`。转出来的文件不加密。

## WPS 自己的格式

WPS Office 的 wps、et、dps 就是 Word、Excel、PowerPoint 97–2003 的二进制格式换了扩展名：OLE 复合文件，根上是 `WordDocument`、`Workbook`、`PowerPoint Document` 这几个标准的流，另加 WPS 自己的流与属性（`WpsCustomData`、`ETExtData`、`KSOProductBuildVer`）。核对过的真实文件是 Apache Tika 的测试文件里 WPS Office 11 写的 doc、xls、ppt（`tests/files/testWPSAttachment.xls` 留作用例）；LibreOffice 26.2 的过滤器登记也把 wps、et、dps 归在 Word 97、Excel 97、PowerPoint 97 的过滤器下。所以它们不能不经转换直接读：office 只读 OOXML，这几种格式与 doc、xls、ppt 一样先经 `toOoxml`。没找到许可清楚、扩展名就是 wps、et、dps 的公开文件；Gear 只看内容不看扩展名，这不影响结论。WPS 另存为 docx、xlsx、pptx 的文件本来就是 OOXML，office 直接读。

## 基础服务

转换在部署的基础服务“Office 转换”里做（launchpad `gears/README.md` 第 4 节）：一套部署一份，Gear 按配置里的地址直接调。这是第一个用到它的 Gear，下面是选定的产品与跑法；以后用到它的 Gear 照这一套。

- **产品**：[`lokd/`](lokd/main.go)，本仓库里一个单独的 Go 模块与程序（用 cgo，所以不进 Gear 与主程序的构建），建在 [gotenberg/lok](https://github.com/gotenberg/lok) v0.0.16（MIT，Gotenberg 9 的内核）上，用 LibreOfficeKit 驱动 LibreOffice 26.8.3（MPL-2.0；26.2 一线 2026-11-30 停止支持，26.8.3 是修全 2026 年全部安全公告的最低版本）。不要 Python、不要 UNO 套接字。
- **lokd 做什么**：`lokd serve --socket <路径> --program <LibreOffice 的 program 目录> --profile service/registrymodifications.xcu --workers N --restart-after N --timeout 时长`。它起 N 个工作进程，每个在自己的新配置目录里常驻一个 LibreOffice、一次转一个文件；文件在它们之间排队。一个转换超过时间（`--timeout`，调用方经 `Lokd-Timeout` 要的更短就按更短）或调用方断开，就杀掉那个工作进程再起一个；工作进程崩溃也再起一个；每个工作进程转满 `--restart-after` 次就换新的（LibreOffice 每次转换都漏一点内存，gotenberg/lok 的 README 说约 0.5 MiB）。它只听 Unix 套接字，请求是 `POST /convert?to=docx|xlsx|pptx|pdf&ext=<扩展名>`，文件在请求体里；错误回 JSON 的 `code`（`load_failed`、`invalid_password`、`save_failed`、`timeout`、`crashed`），Gear 把它们换成文件的问题。
- **网络隔离是底线**：配置目录挡住已知的取外部资源的路径，但 2026 年还在不断发现新的，所以服务必须在没有网络的命名空间里跑。lokd 只用 Unix 套接字，这一点直接成立。systemd 的单元（系统级的服务；用户级的 systemd 在本机设不了 `PrivateNetwork=` 与 `IPAddressDeny=`，实测不生效）：

  ```ini
  [Service]
  ExecStart=/opt/officeconvert/lokd serve --socket /run/officeconvert/lokd.sock --program /opt/libreoffice26.8/program --profile /opt/officeconvert/registrymodifications.xcu --workers 4 --restart-after 100 --timeout 120s --work /var/tmp/officeconvert
  RuntimeDirectory=officeconvert
  PrivateNetwork=yes
  NoNewPrivileges=yes
  ProtectSystem=strict
  ProtectHome=yes
  PrivateTmp=yes
  ReadWritePaths=/var/tmp/officeconvert
  MemoryMax=4G
  Restart=always
  ```

  主程序的账号要能连 `/run/officeconvert/lokd.sock`（同组，或 `RuntimeDirectoryMode=` 放宽）。测试与基准里没有 root，用 bubblewrap 的 `--unshare-net` 起同样的命名空间（`internal/lokd`）。
- **配置目录**：每个工作进程的配置目录由 [`service/registrymodifications.xcu`](service/registrymodifications.xcu)（Go 里是 `service.Profile`）开始：宏的安全级别“非常高”（`MacroSecurityLevel` 3，没有受信任的位置，文档自己的宏不跑；不用 `DisableMacrosExecution`，因为 gotenberg/lok 自己要跑一个 Basic 宏来重置区域设置）、关掉 OLE 与 DDE（`DisableActiveContent`）、不取文档外的链接（`BlockUntrustedRefererLinks`）、链接一律不更新、打开时不重算公式、不写锁文件与恢复信息。LibreOffice 26.8.3 默认已经不取用例里的那几种链接（26.2.6 会取链接的图片），`TestIsolationStopsFetches` 查网络隔离本身挡得住。
- **不带 JRE**：部署的 LibreOffice 不装 Java（TDF 的包里 Java 只在报表生成器、NLPSolver 等扩展与 Base 里，一个都不装），2026 年 JDBC、HSQLDB 一类的公告因此碰不到；也不装 Base 与 GStreamer。
- **装 LibreOffice**：用 The Document Foundation 的 Linux x86-64 deb 包（`LibreOffice_26.8.3_Linux_x86-64_deb.tar.gz`，核对发布的 sha256），只装 ure、核心、Writer、Calc、Impress、Draw、Math、图形过滤器、字体、en-US 与 libreofficekit-data；用 `dpkg-deb -x` 解到一个目录也能跑。构建 lokd 要 LibreOfficeKit 的四个头文件（LibreOffice 源码 `include/LibreOfficeKit/`，或发行版的 `libreofficekit-dev`），`CGO_CFLAGS=-I` 指向它们。
- **Gear 怎样连**：配置 `converter.addresses` 列出 lokd 的 `unix:///run/officeconvert/lokd.sock`（拆到别的机器上时是 `http://主机:端口`，由那边的转发接到套接字）；一个文件交给下一个地址，连不上就换一个，都连不上回 `officeconvert.unavailable`（可以重试）。清单的 `services` 写明要的产品、版本与配置文件。
- **几个工作进程**：同时转几个就配几个。一个工作进程空闲时与内存峰值的实测见 `candidates.yaml` 的 OUTSIDE 读数；给服务设 `MemoryMax`。
- **卡住与崩溃**：一个文件超过 `limits.seconds` 是 `too_slow`，LibreOffice 在转换中崩溃是 `crashed`；两种都由 lokd 杀掉并换掉那个工作进程（本机约 1–2 秒），排队的文件照常转。调用方的时间预算用完时 Gear 立刻回 `gear.timeout`，lokd 看到连接断开就杀掉那个工作进程。lokd 自己退出由 systemd 重启。
- **LibreOfficeKit 不收导入过滤器**：文件以它的格式的扩展名交过去，LibreOffice 的类型检测先试扩展名的那一种，再看内容。
- **比过的跑法**：同一个 LibreOffice 26.8.3 的三种跑法同条件计时——lokd、unoserver v3.7 的进程池（XML-RPC 只走 TCP，放进没有网络的命名空间就连不上；加了密的二进制 Office 文件给了密码能打开）、每个文件起一次 `soffice --convert-to`；读数与理由在 `candidates.yaml`。Gotenberg 9.16 只出 PDF、官方只发容器，它的内核就是 lokd 用的 gotenberg/lok，只记录。

## 不可信的输入

每个文件进转换服务之前，Gear 先按内容（不按扩展名）认格式、查容器（契约 `info.description` 列了每一项）：ZIP 包查条目数、声明的与实际解压的大小、压缩比、每个条目的 CRC，XML 部件不许有 DOCTYPE（LibreOffice 自己写在 Basic 宏库里的那一种例外：只有公共标识与文件名，没有内部子集）；OLE 复合文件查文件头、DIFAT、FAT、目录与每个流的扇区链（不成环、够它声明的大小）。认出的格式决定转换服务用哪个导入过滤器，文件不会落到 LibreOffice 别的过滤器手里。转换服务里不跑宏、不取链接、不执行嵌入的对象（上一节的配置目录），每个文件有时间与页数的上限；层层嵌套的 RTF 与 ODF 也是有结果的转换，不会卡住。

## 字体

转 PDF 时字体嵌入（子集），转换服务的机器上没有能画某个字的字体时，那个字画成缺字的方框，所以字体是部署的一部分。部署要带：

| 字体 | 用于 | 许可 |
| --- | --- | --- |
| Noto Sans CJK、Noto Serif CJK | 中文、日文、韩文 | SIL OFL 1.1 |
| Noto Sans、Noto Serif 与各文字的 Noto（Arabic、Naskh Arabic、Hebrew、Devanagari、Thai 等，Ubuntu 的 `fonts-noto-core`） | 拉丁、阿拉伯、希伯来、天城文、泰文等，从右到左与复杂排版的文字 | SIL OFL 1.1 |
| DejaVu Sans | LibreOffice 在没指定字体的文档里画阿拉伯文、希伯来文时选它 | Bitstream Vera 许可（自由使用、可再分发） |
| Liberation Sans、Serif、Mono | 与 Arial、Times New Roman、Courier New 等宽，换行与分页不变 | SIL OFL 1.1 |
| Carlito、Caladea | 与 Calibri、Cambria 等宽（Word 2007 起的默认字体）；TDF 的 LibreOffice 26.8.3 自带这两套 | SIL OFL 1.1 |

`TestFontsDrawEveryScript` 查生成的七种文字的文档转出的 PDF 里，每种文字都用了上表里覆盖它的字体（LibreOffice 26.8.3 自带的 Noto Sans 也盖住天城文）。测试照部署带上 Carlito 与 Caladea（`FONTCONFIG_FILE` 指向一份加了它们的目录的配置，不改系统）。微软的字体与中文的商业字体（宋体、黑体）不能随部署分发，项目有授权时由项目自己装。Compatifont（Office 字体的度量替身，含中文）等维护者判断它的法律问题之后再说。

## 测试

- 测试要转换服务：测试自己构建 lokd（`go build ./lokd`，cgo；或用 `OFFICECONVERT_LOKD` 给的现成程序），在 bubblewrap 的 `--unshare-net` 里起两个工作进程（`internal/lokd`）。LibreOffice 的 program 目录从 `OFFICECONVERT_LIBREOFFICE` 来（不给时是发行版的 `/usr/lib/libreoffice/program`）；字体照部署由 `FONTCONFIG_FILE` 给。还要 bubblewrap、bash 与 poppler-utils 的 `pdftotext`（读 PDF 的文字）。这些只在测试时用，不随 Gear 分发。CI（`.github/workflows/ci.yml` 的 `apt-packages`）从 apt 装 `libreofficekit-dev`、`libreoffice-writer-nogui`、`libreoffice-calc-nogui`、`libreoffice-impress-nogui`、`bubblewrap`、`poppler-utils` 与上面的字体；`ubuntu-latest` 是 Ubuntu 26.04，装到的是发行版的 LibreOffice 26.2，不是部署钉住的 26.8.3（本机用发行版的 26.2.6 跑过整套测试，通过）。运行器上没有 unoserver、uv 与 jubarte，`bench/` 的正确性测试里它们的用例数是 0，测试不因此失败；没有 systemd 的用户实例时 lokd 不进 scope，OUTSIDE 读数为空。
- 期望值不出自转换本身：转出的 OOXML 由 office Gear 读回，PDF 的文字由 pdftotext 读出、字体由 pdf Gear 列出，和输入里的文字比——二进制的输入由 Apache POI 读（[`tests/sources/poi.json`](tests/sources/poi.json)，读的程序是 [`tests/sources/poi/Extract.java`](tests/sources/poi/Extract.java)），生成的输入由生成器给出，OOXML 的输入由 office Gear 读。页数取自 Word 写在文件里的页数，没有的取自直接调 LibreOffice 的结果（[`tests/sources/soffice.json`](tests/sources/soffice.json)）。pdf Gear v0.2.0 从 LibreOffice 的 PDF 里取文字时会漏字（`SampleDoc.doc` 的 “Black” 少了 k），所以文字改用 pdftotext，修好后换回 pdf Gear。
- 用例的文件在 `tests/files/`，每个的出处、许可与期望值写在生成器 [`tests/make/main.go`](tests/make/main.go) 的表里：Apache POI 与 Apache Tika 的测试文件（Apache-2.0），LibreOffice 的测试文件（MPL-2.0），`encrypted-secret.docx` 是 LibreOffice 26.2.6 把生成的文档加了密码 `secret` 存的。别的用例由 [`tests/make/docs.go`](tests/make/docs.go) 生成。

## 开发约定

- 契约：[`contract/openapi.yaml`](contract/openapi.yaml)；清单：[`gear.yaml`](gear.yaml)。改了契约后跑 `go generate ./gen/...`，再 `go mod tidy`。
- 各语言的实现都要通过的用例：`tests/cases/<操作>.json`，一个操作一个文件（`operation`、`cases`）。每个用例是一批里的一项：`params` 是整批共用的参数，`gear_test.go` 的 `batch` 写明哪几个字段组成请求里的一项（`input:file` 把用例的 `input` 放进那一项的 `file`），其余字段是这一项的结果；转出的文件（`file`）列在 `echo` 里，不参与比较，它的内容由读回的测试查。`note` 是用例的说明，不参与比较。读与比只在 `internal/casejson`，`gear_test.go` 与 `bench/` 都用它。
- Go：`github.com/ZhijieGears/officeconvert`；`officeconvert.New(数据目录, 配置)` 实现生成的 `gen.Handler`，`Open`、`Handler`、`Manifest` 与 `New` 的签名每个 Gear 都一样（这个 Gear 没有数据，收数据目录、不用它；gearcheck 核对），launchpad 在进程内直接调，远程调用用 `gen.Client`。操作的错误响应引用契约里的 `#/components/responses/Problem`，`Gear.NewError` 填它。
- 单独运行：`gear-officeconvert serve --socket PATH` 或 `--port N --config FILE`（配置要有 `converter.addresses`，指向 lokd）；`/healthz`、`/manifest` 与 `Gear-Timeout` 头来自 [gearkit](https://github.com/ZhijieGears/gearkit)。
- 每个期望值写明出处（launchpad `gears/README.md` 2.4 节）：每个用例的 `source` 是外部出处的网址，或 `reference`（`tests/make/` 生成的、或 `tests/sources/` 下存的参照输出）。`TestCaseSources` 查每个用例都写了。
- `tests/make/`：生成用例与生成文档的文字，`go run ./tests/make tests`；`TestGeneratedCasesAreCurrent` 重新生成、逐字节比提交的文件；它不导入被测的实现。
- 这个 Gear 没有加载单位：它不读数据、不建表，所有的重活在转换服务里。

功能目录分给这个 Gear 的功能：

- 旧 Office 格式（doc、xls、ppt）、WPS（wps、et、dps）、ODF、RTF 转成 docx、xlsx、pptx
- docx、xlsx、pptx 转 PDF

每个功能做到了哪一步、依据哪些标准、五类候选找到了什么、比过哪些、选了哪个：[`candidates.yaml`](candidates.yaml)（写法见 devkit 的 README）。

## 候选与选择

用 devkit 的 `gearbench` 量（用法与 `bench/` 的约定见 devkit 的 README），原始输出在 `bench/results/`；报“可以测了”之前跑 `gearbench -check <部分名>…`。量之前要有测试那一节的环境，外加 `OFFICECONVERT_UNOSERVER`（unoserver v3.7，可以跑在 LibreOffice 26.8.3 自带的 Python 上）；`bench/` 的程序自己起各个服务。`bench/` 的分工：

- `bench/cases`：每个部分的用例，从 `tests/cases/` 选出不带密码、转换成功的用例（`转 PDF` 只取 OOXML 的）。
- `bench/adapt/<候选>`：每个候选怎样调。`own` 是这个 Gear 经 lokd；`unoserver` 是两个 unoserver 实例的进程池；`soffice` 是每个文件起一次 `soffice --convert-to`；`external` 是不经 LibreOffice 的 office_oxide、HuiTurn 三件套与 jubarte（只跑正确性）。`convsvc` 把每个服务放进它自己的 systemd scope。
- `bench/adapt/readings`：Go 的基准看不到服务进程的消耗，每轮前后读服务的 cgroup 的 `cpu.stat` 与 `memory.peak`（每个文件起一次的 soffice 读它的 rusage），在基准的输出里每个候选印一行 `OUTSIDE <部分> <候选> calls … cpu-ns/value … peak-B …`。
- `bench/compare/parts.go`：每个部分的候选；转出的文件逐字节不定，`Check` 只比格式、页数与问题；`TestCandidateTexts` 再把 `转 OOXML` 的每个候选转出的文件由 office Gear 读回、数 Apache POI 读到的文字，印 `TEXTS` 行。
- `bench/footprint/<程序>/main.go`：每个候选只带它的常驻内存程序（Go 进程的堆；服务的内存看 OUTSIDE）。
- `bench/native/office2pdf`：office2pdf 0.12.1 的原生量法（Rust），列在 `bench/native.yaml`。
- `bench/fidelity`：docx 转 PDF 的保真，对 neurotic_docx_bench 2026-12 的 30 份文件（ODC-By 1.0；文件本身另有权利，不进仓库，用的文件名与 sha256 在结果里）与 Word 导出的 PDF 打分：`go run ./fidelity --dir <子集> --jubarte … --docxide … --office2pdf …`，结果在 `bench/results/fidelity-2026-12-19.json`。jubarte 94.73、LibreOffice 92.31、office2pdf 89.40、docxide-pdf 85.29；jubarte 与 LibreOffice 的差在波动之内，docx 转 PDF 仍走基础服务。

### 结论

两个部分都选 lokd（自己写的这一行）：LibreOffice 26.8.3 经 LibreOfficeKit 常驻在 lokd 的工作进程里。读数是 2026-12-19 在本机（i5-12450H，性能电源模式，别的程序约占 0.4 核）两轮的中位数，原始输出在 `bench/results/2026-12-19-2f0b6dd/`，服务进程的 CPU 与内存峰值是其中的 OUTSIDE 行：

| 部分 | 跑法 | 每份耗时 | 服务进程的 CPU | 内存峰值 |
| --- | --- | --: | --: | --: |
| 转 OOXML（12 份） | lokd（2 个工作进程） | 24.2 ms | 27 ms | 320 MB |
| | unoserver（2 个实例） | 106 ms | 73 ms | 398 MB |
| | 每份起一次 soffice | 400 ms | 415 ms | 439 MB |
| 转 PDF（5 份 OOXML） | lokd | 64 ms | 62 ms | 378 MB |
| | unoserver | 97 ms | 96 ms | 504 MB |
| | 每份起一次 soffice | 566–584 ms | 约 480 ms | 426 MB |
| | office2pdf（Rust，原生） | 133 ms | 133 ms | 常驻 184 MB，每份分配 272 MB |

- **波动**：每个读数两轮相差不超过 3.1%（差得最多的是每份起一次 soffice 转 PDF：566 与 584 ms），候选之间的差是 1.5–16 倍，远在波动之外。
- **docx 转 PDF 的保真**（`bench/fidelity`，30 份与 Word 自己导出的 PDF 比）：

  | 候选 | 分数 | 失败 |
  | --- | --: | --: |
  | jubarte 0.21.0 | 94.73 | 0 |
  | LibreOffice 26.8.3（lokd） | 92.31 | 0 |
  | office2pdf 0.12.1 | 89.40 | 0 |
  | docxide-pdf 0.23.2 | 85.29 | 0 |

- **为什么纯 Rust 的转换器不胜出**：jubarte 与 docxide-pdf 只转 docx，转不了 xlsx、pptx，更转不了 doc、ODF、RTF，基础服务因此省不掉；jubarte 比 LibreOffice 高 2.41 分，30 份的配对标准误 2.67，19 份更高，差在波动之内（公开榜单上的 78.35 对 58.80 出自它的作者，这里没有复现出那样的差距）。office2pdf 三种都转，但慢一倍、每份分配 272 MB，docx 的分数也低于 LibreOffice，加密的 OOXML 与旧格式都不收。所以 docx、xlsx、pptx 转 PDF 都走基础服务。
- **什么时候该复测**：LibreOffice 换大版本或 gotenberg/lok 换版本时；纯 Rust 的转换器（jubarte、office2pdf）支持了 xlsx 与 pptx，或者 docx 的分数明显超过 LibreOffice 时；工作进程数或 `restart-after` 的设法改了时。

## 版本

Go 1.27.5；gearkit go v0.10.0；gotenberg/lok v0.0.16；LibreOffice 26.8.3。

## 许可证

Apache-2.0。
