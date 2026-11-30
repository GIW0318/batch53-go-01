# batch53-go-game-av-04 / forensic_mark_embedder

模块路径：`gsb/batch53-go-game-av-04`
包名：`task`
实现文件：`forensic_mark_embedder.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-game-av-04` 导入实现）

## 题面

取证水印上线后，版权方在一段被二次分发的片子里提取不到会话标识：画面被裁掉一圈、缩到七百二十宽之后，原来分散在四角的标记几乎全丢；偶尔能取到两个互相矛盾的载荷，后台却直接按先到的那条结案，运营拿着两份工单对不上；还有一次同一个载荷被分给了两个正在跑的会话，追责链断在中间。落点在模块 gsb/batch53-go-game-av-04 的 forensic_mark_embedder.go，类型 ForensicMarkEmbedder，包名 task，请把这条取证链路修好。

公开签名保持如下：

NewForensicMarkEmbedder(cfg ForensicConfig) *ForensicMarkEmbedder
IssuePayload(session string, output int, bits []uint8) (Payload, error)
PlanSegments(payloadID string, segments int) ([]SegmentMark, error)
Embed(payloadID string, segment, frame, strength int) error
Extract(votes []Vote) (ExtractReport, error)
Verify(payloadID string, bits []uint8) (bool, error)
Redundancy(payloadID string) (int, error)
ResolveConflict(first, second string) (string, error)
Conflicts() []ConflictRecord
Query(payloadID string) (PayloadState, error)
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 会话为空白、输出序号为负、载荷为空、载荷位数超上限或出现非零一取值时，分别返回 ErrInvalidSession、ErrInvalidOutput、ErrInvalidPayload，被拒绝的请求不占用会话名额。
2. 同一会话同一输出重复签发返回 ErrDuplicateIssue，首次签发的载荷标识与位串保持不变；活跃会话数达到上限后，新会话签发返回 ErrSessionLimit，老会话增加输出不受影响。
3. 校验和要能识别位串被改动，位串不一致返回假；未知载荷返回 ErrUnknownPayload。
4. 分段数只接受一到上限之间，越界返回 ErrInvalidSegments；未签发的载荷做分段返回 ErrUnknownPayload，未分段的载荷直接嵌入返回 ErrPlanMissing。
5. 每片段嵌入位置数受上限约束，冗余总份数低于下限时整次分段返回 ErrInsufficientRedundancy，不得少发几份照常返回。
6. 帧号只接受零到每片段帧数上限减一，越界返回 ErrFrameOutOfRange；嵌入强度只接受一到一百，越界返回 ErrInvalidStrength。
7. 同一片段的位置用尽后继续嵌入返回 ErrSegmentFull，已嵌入份数不增加。
8. 冗余票数不足时返回未决而不是猜测载荷，未决结果不写入冲突表。
9. 同一载荷在旧会话过期前不得重新签发，过期后复用要提升载荷代际，两个活跃会话不能共用同一载荷。
10. 提取按片段与位置去重，低置信度的票不计入；几何变换后只接受落在有效画面区域的票，被裁掉的边缘票不计入冗余。
11. 两个载荷票数相同且都达到下限时记为冲突并返回 ErrConflictTie，票数不同时票多者胜；冲突表达到容量后淘汰最旧记录。
12. 快照保留载荷、片段映射、冗余票与冲突记录，恢复后按原票数继续裁决；载荷损坏返回 ErrBadSnapshot 且不破坏当前台账。

硬性约束：载荷长度、每片段嵌入次数、冗余份数、同时活跃会话数与冲突表容量都是硬上限，不能靠追加记录绕过；并发签发与提取必须原子更新会话表与冲突表，活跃会话数在任何时刻都不得超过上限；快照必须原子读取，恢复要么全成要么全不成。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发签发与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
