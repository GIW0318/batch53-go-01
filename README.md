# batch53-go-safety-net2-04 / websocket_deflate_guard

模块路径：`gsb/batch53-go-safety-net2-04`
包名：`task`
实现文件：`websocket_deflate_guard.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-safety-net2-04` 导入实现）

## 题面

浏览器端打开压缩后，聊天消息偶尔变成乱码，长消息在到达一半时直接被丢弃，服务端日志里同一连接上的消息越压越慢，还有一条很小的压缩帧把解压内存瞬间打满。问题落点在模块 gsb/batch53-go-safety-net2-04 的 websocket_deflate_guard.go，包名为 task，类型 WebsocketDeflateGuard。该类型负责 WebSocket 握手时的 permessage-deflate 协商与压缩预算：解析扩展参数，选择窗口位与上下文接管，按完整消息压缩和解压，并对压缩后大小、解压后大小与压缩比设上限。

关键方法保持如下签名：
NewWebsocketDeflateGuard(limits Limits) *WebsocketDeflateGuard
Negotiate(offer string) (Response, error)
Params() (Params, bool)
SetLimits(limits Limits) error
Compress(message []byte) ([]byte, error)
Decompress(message []byte) ([]byte, error)
CompressFragments(fragments [][]byte) ([]byte, error)
DecompressFragments(fragments [][]byte) ([]byte, error)
Stats() Stats
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：
1、扩展报价为空或只有空白时返回 ErrInvalidOffer；报价里没有 permessage-deflate 时返回 ErrUnsupportedExtension，不能退回未压缩却报告协商成功。
2、同一扩展参数重复出现返回 ErrDuplicateParameter；未知参数、无值参数被强行赋值都返回 ErrInvalidOffer，整次协商失败。
3、窗口位只接受 8 到 15，越界返回 ErrWindowBitsRange；被拒绝的报价不得留下任何已确定的参数。
4、客户端与服务端的窗口位取双方都支持的最大值，报价里声明较小的窗口位不能把本地能力一起压低。
5、上下文接管取双方都接受的选项，协商完成后参数固定，再次协商返回 ErrAlreadyNegotiated，连接中途不能改窗口位或接管方式。
6、未完成协商时压缩与解压都返回 ErrNotNegotiated；空消息压缩返回 ErrEmptyMessage，空载荷或不是有效压缩流的载荷解压返回 ErrInvalidPayload。
7、压缩后大小超过预算返回 ErrCompressedTooLarge，不截断、不静默改写；上限字段为负时 SetLimits 返回 ErrInvalidLimits 并保留原预算。
8、解压后大小超过预算，或解压后大小与压缩载荷之比超过压缩比上限，都返回 ErrCompressionBomb，且不得把部分解压结果交给调用方。
9、分片消息按完整消息压缩与解压，不能逐片重置上下文，也不能把片边界当成消息边界；片数要计入统计。
10、同一连接的并发压缩与解压必须串行化，统计与上下文在并发下保持一致；失败的压缩或解压不得推进统计或破坏上下文。
11、快照要保存协商参数、窗口位、上下文接管选项、压缩预算、上下文与统计，恢复后压缩与解压结果和恢复前一致；载荷损坏返回 ErrBadSnapshot 且不破坏现有状态。

硬性约束：同一连接的协商、压缩、解压、预算调整与统计更新必须在同一临界区内完成，压缩上下文不能在半次消息后被另一条消息复用；快照必须原子读取，恢复要么全成要么全不成，重启后窗口位、接管选项与上下文不得丢失；压缩后大小、解压后大小、压缩比与窗口位都是硬边界，不能靠分片或分批绕过。

验收：在包目录执行 go test ./...，仓库自带的十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发压缩、分片消息与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
