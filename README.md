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
- **加密的文件**：给了密码就用它打开；没有密码或密码不对是 `encrypted`。Office 的默认密码 VelvetSweatshop 加密的文件不用给密码也能打开，所以加密的文件都先试一次。转出来的文件不加密。LibreOffice 26.2.6 打不开用例里那份加了密的 PowerPoint 97–2003 文件（`Password_Protected-hello.ppt`，给了正确的密码也一样），它的结果是 `encrypted`。

## WPS 自己的格式

WPS Office 的 wps、et、dps 就是 Word、Excel、PowerPoint 97–2003 的二进制格式换了扩展名：OLE 复合文件，根上是 `WordDocument`、`Workbook`、`PowerPoint Document` 这几个标准的流，另加 WPS 自己的流与属性（`WpsCustomData`、`ETExtData`、`KSOProductBuildVer`）。核对过的真实文件是 Apache Tika 的测试文件里 WPS Office 11 写的 doc、xls、ppt（`tests/files/testWPSAttachment.xls` 留作用例）；LibreOffice 26.2 的过滤器登记也把 wps、et、dps 归在 Word 97、Excel 97、PowerPoint 97 的过滤器下。所以它们不能不经转换直接读：office 只读 OOXML，这几种格式与 doc、xls、ppt 一样先经 `toOoxml`。没找到许可清楚、扩展名就是 wps、et、dps 的公开文件；Gear 只看内容不看扩展名，这不影响结论。WPS 另存为 docx、xlsx、pptx 的文件本来就是 OOXML，office 直接读。

## 基础服务

转换在部署的基础服务“Office 转换”里做（launchpad `gears/README.md` 第 4 节）：一套部署一份，几个转换实例，Gear 按配置里的地址直接调。这是第一个用到它的 Gear，下面是选定的产品与跑法；以后用到它的 Gear 照这一套。

- **产品**：[unoserver](https://github.com/unoconv/unoserver) v3.7（MIT，Python）跑在 LibreOffice（MPL-2.0；测的是 26.2.6.3）上。一个 unoserver 实例带一个常驻的 LibreOffice，经 XML-RPC 收文件、回结果，一次转一个文件。
- **怎样跑**：每个实例一个 systemd 服务，`Restart=always`：
  `unoserver --interface 127.0.0.1 --port <端口> --uno-port <另一个端口> --user-installation <这个实例自己的配置目录> --temp-dir <磁盘上的目录> --conversion-timeout <limits.seconds>`，环境变量 `TMPDIR` 指向这个实例自己的临时目录（LibreOffice 被杀时把它的 `lu*.tmp` 目录留在那里，服务重启时清掉）。
  unoserver 要装在带 LibreOffice `uno` 模块的 Python 里（Ubuntu 的 `python3-uno`；建一个带系统包的虚拟环境再 `pip install unoserver==3.7`）。Ubuntu 还没有它的包。
- **配置目录**：每个实例的配置目录在第一次启动前放进 [`service/registrymodifications.xcu`](service/registrymodifications.xcu)（Go 里是 `service.Profile`）：关掉宏（`DisableMacrosExecution`、`MacroSecurityLevel` 3）、关掉 OLE 与 DDE（`DisableActiveContent`）、不取文档外的链接（`BlockUntrustedRefererLinks`：图片与对象的链接，不论是网址还是本机文件）、链接一律不更新（Writer 与 Calc 的 `Update/Link`）、打开时不重算公式（`OOXMLRecalcMode`、`ODFRecalcMode`：保留文件里存的结果，`WEBSERVICE` 这类函数也就不会联网）、不写锁文件与恢复信息。LibreOffice 默认的配置会去取文档里链接的图片（`TestNoLinkFollowed` 的对照组），所以这份配置是必需的。
- **几个实例**：一个实例同一时间只转一个文件，Gear 把各个请求的文件分给空着的实例；同时转几个就配几个实例。一个实例空闲时约 145 MB（unoserver 40 MB 加 LibreOffice 104 MB），转过一些文件后 LibreOffice 涨到约 380 MB（本机 32 次转换后的读数），给每个实例的服务设 `MemoryMax`。
- **Gear 怎样连**：配置 `converter.addresses` 列出每个实例的 `http://主机:端口`（[`gear.yaml`](gear.yaml) 的 `config`）；清单的 `services` 写明要的产品、版本与配置文件。
- **卡住与崩溃**：一个文件超过 `limits.seconds` 是 `too_slow`；unoserver 的 `--conversion-timeout` 同时结束 LibreOffice 并退出，由 systemd 重启（本机约 7 秒）。LibreOffice 在转换中崩溃，那个文件是 `crashed`，同样由 systemd 重启。调用方的时间预算用完时 Gear 立刻回 `gear.timeout`；被放下的转换在那个实例上跑完之前，Gear 不再把文件交给它（先问它空没空），所以后面的文件不替前面的背时间。所有实例都连不上时回 `officeconvert.unavailable`（可以重试）。
- **隔离**：转换服务只听本机或内部网络。配置目录挡住了链接与宏；部署另用 systemd 的沙箱限住它能碰的文件（`ProtectSystem=strict`、`ProtectHome=yes`、`PrivateTmp=yes`、`ReadWritePaths=` 只给配置目录与临时目录、`NoNewPrivileges=yes`）。
- **为什么是常驻的 unoserver**：每个文件起一次 `soffice --convert-to` 的启动开销约 0.2 秒（kb知识库 16.04.02.18 实测），本机粗测小文件常驻的快 2.5–4.5 倍；同条件的计时见 [`candidates.yaml`](candidates.yaml) 的 `soffice` 一项。常驻要人看管：实例由 systemd 重启，文件之间由上面“卡住与崩溃”的做法隔开。Gotenberg 只出 PDF，用它就要再跑一份 LibreOffice 来出 OOXML；JODConverter 与 Collabora Online 是同一个引擎外面再套一个 Java 或 C++ 的服务；理由逐个写在 `candidates.yaml`。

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
| Carlito、Caladea | 与 Calibri、Cambria 等宽（Word 2007 起的默认字体） | SIL OFL 1.1、Apache-2.0 |

`TestFontsDrawEveryScript` 查生成的七种文字的文档转出的 PDF 里，每种文字都用了上表里覆盖它的字体。本机没装 Carlito 与 Caladea，用 Calibri 的文档改用 Noto Sans 排，分页可能与 Word 不同。微软的字体与中文的商业字体（宋体、黑体）不能随部署分发，项目有授权时由项目自己装。

## 测试

- 测试要转换服务：测试自己起两个 unoserver 实例（`internal/unoserver`，照上面的跑法，实例退出就重启）。unoserver 从环境变量 `OFFICECONVERT_UNOSERVER` 或 `PATH` 找，没有就失败；测试还要 `soffice`（对照组直接调它）与 poppler-utils 的 `pdftotext`（读 PDF 的文字）。这三样只在测试时用，不随 Gear 分发。CI 要装 `libreoffice-writer`、`libreoffice-calc`、`libreoffice-impress`、`python3-uno`、`poppler-utils`、上面的字体与 unoserver。
- 期望值不出自转换本身：转出的 OOXML 由 office Gear 读回，PDF 的文字由 pdftotext 读出、字体由 pdf Gear 列出，和输入里的文字比——二进制的输入由 Apache POI 读（[`tests/sources/poi.json`](tests/sources/poi.json)，读的程序是 [`tests/sources/poi/Extract.java`](tests/sources/poi/Extract.java)），生成的输入由生成器给出，OOXML 的输入由 office Gear 读。页数取自 Word 写在文件里的页数，没有的取自直接调 LibreOffice 的结果（[`tests/sources/soffice.json`](tests/sources/soffice.json)）。pdf Gear v0.2.0 从 LibreOffice 的 PDF 里取文字时会漏字（`SampleDoc.doc` 的 “Black” 少了 k），所以文字改用 pdftotext。
- 用例的文件在 `tests/files/`，每个的出处、许可与期望值写在生成器 [`tests/make/main.go`](tests/make/main.go) 的表里：Apache POI 与 Apache Tika 的测试文件（Apache-2.0），LibreOffice 的测试文件（MPL-2.0），`encrypted-secret.docx` 是 LibreOffice 26.2.6 把生成的文档加了密码 `secret` 存的。别的用例由 [`tests/make/docs.go`](tests/make/docs.go) 生成。

## 开发约定

- 契约：[`contract/openapi.yaml`](contract/openapi.yaml)；清单：[`gear.yaml`](gear.yaml)。改了契约后跑 `go generate ./gen/...`，再 `go mod tidy`。
- 各语言的实现都要通过的用例：`tests/cases/<操作>.json`，一个操作一个文件（`operation`、`cases`）。每个用例是一批里的一项：`params` 是整批共用的参数，`gear_test.go` 的 `batch` 写明哪几个字段组成请求里的一项（`input:file` 把用例的 `input` 放进那一项的 `file`），其余字段是这一项的结果；转出的文件（`file`）列在 `echo` 里，不参与比较，它的内容由读回的测试查。`note` 是用例的说明，不参与比较。读与比只在 `internal/casejson`，`gear_test.go` 与 `bench/` 都用它。
- Go：`github.com/ZhijieGears/officeconvert`；`officeconvert.New(数据目录, 配置)` 实现生成的 `gen.Handler`，`Open`、`Handler`、`Manifest` 与 `New` 的签名每个 Gear 都一样（这个 Gear 没有数据，收数据目录、不用它；gearcheck 核对），launchpad 在进程内直接调，远程调用用 `gen.Client`。操作的错误响应引用契约里的 `#/components/responses/Problem`，`Gear.NewError` 填它。
- 单独运行：`gear-officeconvert serve --socket PATH` 或 `--port N --config FILE`（配置要有 `converter.addresses`）；`/healthz`、`/manifest` 与 `Gear-Timeout` 头来自 [gearkit](https://github.com/ZhijieGears/gearkit)。
- 每个期望值写明出处（launchpad `gears/README.md` 2.4 节）：每个用例的 `source` 是外部出处的网址，或 `reference`（`tests/make/` 生成的、或 `tests/sources/` 下存的参照输出）。`TestCaseSources` 查每个用例都写了。
- `tests/make/`：生成用例与生成文档的文字，`go run ./tests/make tests`；`TestGeneratedCasesAreCurrent` 重新生成、逐字节比提交的文件；它不导入被测的实现。
- 这个 Gear 没有加载单位：它不读数据、不建表，所有的重活在转换服务里。

功能目录分给这个 Gear 的功能：

- 旧 Office 格式（doc、xls、ppt）、WPS（wps、et、dps）、ODF、RTF 转成 docx、xlsx、pptx
- docx、xlsx、pptx 转 PDF

每个功能做到了哪一步、依据哪些标准、五类候选找到了什么、比过哪些、选了哪个：[`candidates.yaml`](candidates.yaml)（写法见 devkit 的 README）。

## 候选与选择

用 devkit 的 `gearbench` 量（用法与 `bench/` 的约定见 devkit 的 README），原始输出在 `bench/results/`；报“可以测了”之前跑 `gearbench -check <部分名>…`。量之前要有 unoserver（同上面的“测试”）：`bench/` 的程序自己起转换服务。`bench/` 的分工：

- `bench/cases`：每个部分的用例，`Sources[<部分名>]` 从 `tests/cases/` 选出转换成功的用例。
- `bench/adapt/<候选>`：每个候选怎样调，`Prepare(用例) 输入` 与 `Run(输入) 结果`；`自己写` 是这个 Gear 经两个 unoserver 实例，`soffice` 是每个文件起一次 `soffice --convert-to`。
- `bench/compare/parts.go`：每个部分的候选；转出的文件逐字节不定，`Check` 只比格式、页数与问题，内容由根目录的读回测试查。
- `bench/footprint/<程序>/main.go`：每个候选只带它的常驻内存程序。它量的是 Go 进程的堆：转换服务与 soffice 进程的内存与 CPU 不在读数里，见上面“几个实例”的实测。

结论还没有：计时由协调的会话跑。

## 版本

Go 1.27.5；gearkit go v0.10.0；unoserver v3.7；LibreOffice 26.2.6.3。

## 许可证

Apache-2.0。
