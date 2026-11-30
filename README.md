# batch53-go-safety-vuln-01 / pdf_active_content_auditor

模块路径：`gsb/batch53-go-safety-vuln-01`
包名：`task`
实现文件：`pdf_active_content_auditor.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-safety-vuln-01` 导入实现）

## 题面

夜间样本流水线把一批带脚本的 PDF 判成了干净文件，第二天安全运营发现其中两份在打开时静默拉起了外部程序；另一批 PDF 因为增量更新里旧对象被新对象覆盖，审计记录只剩最后一代，值班同学无法回答早先那一版到底引用过什么；还有一台机器导出审计快照时内存被打满，进程反复重启。问题集中在模块 gsb/batch53-go-safety-vuln-01 的 pdf_active_content_auditor.go，包名 task，类型 PdfActiveContentAuditor，测试经 gsb/batch53-go-safety-vuln-01 导入。该类型需要补齐文档登记、对象解析、动作链展开、主动内容标记与结论生成。

关键方法签名保持如下：

NewPdfActiveContentAuditor(cfg AuditConfig) *PdfActiveContentAuditor
RegisterDocument(docID string, doc PdfDocument) error
DocumentIDs() []string
ParseObjects(docID string) ([]ObjectGeneration, error)
ResolveObject(docID string, number int) (ObjectGeneration, bool)
ObjectGenerations(docID string, number int) ([]ObjectGeneration, error)
DecodeStream(docID string, number int, budget int) ([]byte, error)
ExpandActionChain(docID string, start int, maxDepth int) ([]ActionStep, error)
MarkActiveContent(docID string, number int, kind string) error
Verdict(docID string) (AuditVerdict, error)
ExportSnapshot() ([]byte, error)
RestoreSnapshot(data []byte) error

需要修好的行为：

1. 文档标识为空白时登记拒绝并返回 ErrInvalidDocument，被拒文档不得出现在 DocumentIDs 里。
2. 交叉引用样式只接受 classic 与 stream，其它取值返回 ErrMalformedXref；修订集合为空或对象号不大于零同样按畸形交叉引用拒绝。
3. 全文档对象总数超过配置上限时返回 ErrObjectLimit，不得截断后继续登记。
4. 解析结果要覆盖每一次修订里的对象，存放在对象流里的对象同样要出现，不能因为压缩存放而漏检。
5. 同一对象号在后续修订里再次出现时，解析与取值以最新一代为准，代际按修订出现顺序从一代开始递增；最新一代之外的代记录仍要能通过代际查询取回，并保留各自的内容摘要。
6. 流解码支持无过滤器与 flate 两种声明，其它过滤器返回 ErrUnsupportedFilter；声明为 flate 时按 zlib 解压。
7. 解码预算取调用参数与配置预算中的较小值，解压后字节数超过预算返回 ErrBudgetExceeded，不得先全部解压再补判断。
8. 动作链从起始对象出发沿引用逐跳展开，每一步写出起点、终点、目标类型与深度，遇到引用为零的对象结束。
9. 动作链深度上限取调用参数与配置上限中的较小值，超出时返回已经展开的步骤并附 ErrDepthExceeded；链路成环时返回已展开步骤并附 ErrActionCycle。
10. 主动内容标记对同一对象幂等，重复标记只保留一条；标记不存在的对象返回 ErrObjectNotFound。
11. 结论按文档汇总：存在主动内容标记时状态为 risky，没有任何标记时为 clean；加密且无法解密的文档状态为 unaudited，不能判为安全；Findings 与 Active 计数一致。
12. 快照导出包含文档、代记录与标记，导出字节数超过配置上限返回 ErrSnapshotTooLarge；恢复要整体替换当前状态，载荷损坏返回 ErrBadSnapshot 且不动现有数据。

硬约束：登记、解析与标记会被多个采集协程并发调用，同一文档的解析结果与结论在一次调用内保持一致，导出快照时不得看到半新半旧的文档集合；快照恢复要么全部生效要么完全不生效，进程重启后已标记的主动内容与各代摘要必须还在；对象数、解码预算、动作链深度、快照大小四项都是硬上限，不允许靠追加绕过。

验收：在包目录执行 go test ./...，现有十五条用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发与重启恢复请自行构造场景核验；只做本地实现。

## 运行方式

```bash
go test ./...
```
