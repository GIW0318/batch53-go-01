# batch53-go-safety-vuln2-04 / css_exfil_auditor

模块路径：`gsb/batch53-go-safety-vuln2-04`
包名：`task`
实现文件：`css_exfil_auditor.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-safety-vuln2-04` 导入实现）

## 题面

市场页面上线一周后，安全团队在样式表审计里发现两类问题：一类规则通过属性选择器按用户输入逐字符匹配，只要命中就会把访问记录带到外部地址；另一类把外链地址藏在自定义属性里，再通过引用间接加载，肉眼审查完全看不出来。还有些文件因为 @import 指向外部域，加载时把访问者地址一起带了出去。问题集中在模块 gsb/batch53-go-safety-vuln2-04 的 css_exfil_auditor.go，包名 task，类型 CssExfilAuditor，需要补齐样式表摄入、选择器分析、外链清单、风险判定与清洗输出。

关键方法签名保持如下：
NewCssExfilAuditor(cfg AuditConfig) *CssExfilAuditor
IngestSheet(sheetID, site string, version int, text string) error
ParseRules(sheetID string) ([]Rule, error)
ExternalRefs(sheetID string) ([]ExternalRef, error)
Findings(sheetID string) ([]Finding, error)
Report(sheetID string) (SheetReport, error)
Sanitize(sheetID string) (string, error)
Explain(sheetID, code string) string
Snapshot() ([]byte, error)
Restore(data []byte) error
PurgeSite(site string) int

需要修好的行为：
1. 样式表标识与站点非空，正文去空白后为空返回 ErrEmptySheet，同一标识重复摄入返回 ErrDuplicateSheet，版本号必须为正。
2. 样式表总长度超过配置上限返回 ErrSheetTooLarge，已摄入的样式表条目数超过上限返回 ErrSheetLimit。
3. 解析支持规则块、注释、@import 单行与 @font-face 块，注释内容不参与规则与声明计数。
4. 规则数与声明数超过配置上限返回 ErrRuleLimit 或 ErrDeclLimit，不截断后继续分析。
5. 外链清单只收带协议或协议相对的绝对地址，相对路径与 data 地址不算外链，命中绝对地址的外链一律计为高风险。
6. 外链按地址去重，重复出现只保留一条并累计次数，种类按所在声明的用途区分图片、样式表、字体与其它，条目记录来源规则。
7. 通过自定义属性间接引用外链时追到最终地址，展开结果里仍含绝对地址就计入外链，展开层数超过上限按未解析处理。
8. 属性选择器里出现前缀、后缀或子串匹配时记为属性子串选择器，普通的属性存在选择器不算，详情写选择器文本。
9. 同一规则在媒体查询里条件生效时按最宽条件计风险，只要能生效就计入高风险。
10. 正文被截断或含无法识别语法时保留已确认的高风险引用并标记未完成，不整份丢弃。
11. 清洗输出只在原正文上把外链地址替换为空地址，选择器与其余字符保持不变；对同一份样式表重复清洗结果一致。
12. 快照保留样式表、规则版本、结论与未完成标记；按站点清理只删除该站点的样式表并返回条数；报告给出规则数、外链数、版本与风险等级，结论生成后状态为已判定。

硬约束：同一站点的并发分析按摄入时的规则版本结算，一次分析内看到的规则、引用与版本来自同一次摄入；结论只读一次一致快照，不允许半新半旧；规则数、声明数、外链数、样式表总长与样式表条目都是硬上限，不允许靠追加绕过。进程重启后规则版本与已确认结论要凭快照还原。

验收：在包目录执行 go test ./...，现有十五条用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发分析与重启恢复请自行构造场景核验；只做本地实现。

## 运行方式

```bash
go test ./...
```
