# batch53-go-app-server-03 / operation_transform_sequencer

模块路径：`gsb/batch53-go-app-server-03`
包名：`task`
实现文件：`operation_transform_sequencer.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-app-server-03` 导入实现）

## 题面

协同编辑器上线后，两个同事同时修改同一段落，保存后文本互相覆盖：一个客户端看到的句子，另一个客户端看到的是另一句，刷新后还会跳回旧内容。排查发现，服务端给每个操作分配修订号后直接按到达顺序套用，没有把基于旧修订的操作与并发操作做变换；另一个事故是客户端重发同一个操作，正文里多出了一份重复内容。问题落在模块 gsb/batch53-go-app-server-03 的 operation_transform_sequencer.go，包名 task，类型 OperationTransformSequencer，负责单文档的操作定序、变换与确认。

关键方法签名保持如下：

NewOperationTransformSequencer(cfg SequencerConfig) *OperationTransformSequencer
CreateDocument(docID string) error
Submit(docID string, op Operation) (int, error)
Pending(docID string) []Operation
ApplyNext(docID string) (int, bool, error)
Transform(op Operation, concurrent []Operation) (Operation, error)
Confirm(docID string, revision int) error
ChangesSince(docID string, revision int) ([]Operation, error)
Compress(docID string) (int, error)
Text(docID string) (string, bool)
Revision(docID string) (int, bool)
Export() ([]byte, error)
Restore(data []byte) error
Stats() SequencerStats

需要修好的行为：

1. 文档标识为空白返回 ErrInvalidDocumentID；重复创建返回 ErrDocumentExists；新文档修订号为零且正文为空。
2. 提交时操作标识、位置或长度非法返回 ErrInvalidOperation；插入内容超过单操作长度上限返回 ErrOperationTooLong；被拒绝的操作不进入待定队列。
3. 操作携带的基础修订号必须落在保留窗口内，超前或为负返回 ErrInvalidBase；操作自带的文档标识与目标文档不一致返回 ErrDocumentMismatch。
4. 待定操作数达到上限后提交返回 ErrPendingLimit，已有队列保持不变；接受的操作按到达顺序获得连续修订号，状态为已定序。
5. 应用按修订号从小到大推进，每次只应用最旧的一条并返回其修订号；没有待定操作时返回未应用标记而不报错。
6. 插入按位置写入、删除按区间移除，替换等价于先删后插；应用成功后正文与文档修订号同步前进，修订号不跳号。
7. 确认只接受已应用的修订号，未知修订返回 ErrRevisionNotFound；重复确认幂等，不重复计数；已确认状态对外可见。
8. 变更查询返回指定修订号之后的已应用操作，按修订号升序；查询超过当前修订号返回空结果；文档不存在返回 ErrDocumentNotFound。
9. 导出要保留正文、修订号、已应用与待定操作以及确认标记；恢复后修订号、正文与待定队列都保持，待定操作可以继续应用。
10. 载荷损坏返回 ErrMalformedSnapshot，当前内容不变；快照修订号低于当前修订号时恢复返回 ErrRevisionRegression，修订号不得回退。
11. 基于旧修订的并发提交在应用前完成变换，所有客户端最终收敛到同一正文；同一操作标识重复提交只应用一次，返回首次分配的修订号。
12. 压缩只合并已确认的操作，未确认操作必须留在快照里继续可查；基础修订号早于压缩窗口的提交被拒绝并提示重新拉取。

硬性约束：同一文档的定序与应用必须串行，并发提交获得的修订号互不重复且连续；变换与应用必须保证不同客户端顺序收敛到同一结果；待定操作数、单操作长度、历史保留修订数与快照大小都是硬上限，达到上限时拒绝提交并保留现有队列。

验收：在模块目录执行 go test ./...，十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发提交与恢复请自行构造场景核验；只做本地实现。

## 运行方式

```bash
go test ./...
```
