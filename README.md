# batch53-go-safety-net2-02 / http1_pipeline_guard

模块路径：`gsb/batch53-go-safety-net2-02`
包名：`task`
实现文件：`http1_pipeline_guard.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-safety-net2-02` 导入实现）

## 题面

网关升级后，一批使用 HTTP/1.1 长连接的客户端开始收到错位响应：同一个 TCP 连接上后一个请求的响应先写出，客户端把订单查询的结果当成了支付结果；还有客户端把上一个请求的请求体尾部当成下一个请求的起始行，网关直接把脏字节解析成了新请求；夜间批量任务在连接半关闭后仍然不断提交新请求，队列越堆越长。问题落点在模块 gsb/batch53-go-safety-net2-02 的 http1_pipeline_guard.go，包名为 task，类型 PipelineOrderGuard。该类型按连接登记流水线请求，约束响应只能按同一顺序写出，并维护连接从空闲、有请求排队、响应就绪到已写出或已关闭的过程。

关键方法保持如下签名：
NewPipelineOrderGuard(limits Limits) *PipelineOrderGuard
Open(conn string) error
RegisterRequest(conn string, spec RequestSpec) (RequestInfo, error)
ReadBody(conn string, seq int, n int) (int, error)
ReadyResponse(conn string, spec ResponseSpec) (int, error)
WriteResponse(conn string) (WriteOutcome, error)
HalfClose(conn string) error
Close(conn string) (CloseOutcome, error)
InFlight(conn string) (int, error)
Request(conn string, seq int) (RequestInfo, bool)
Connection(conn string) (ConnStats, bool)
Stats() PipelineStats
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：
1、连接标识为空时打开、登记、写出都必须拒绝并返回 ErrInvalidConnection；重复打开同一连接返回 ErrConnectionExists，未打开的连接返回 ErrConnectionNotFound。
2、请求序号必须从一并逐条递增，空白方法或空白路径、负的头长度或负的请求体长度都返回 ErrInvalidRequest，跳号返回 ErrSequenceOutOfOrder，被拒绝的请求不占用在途名额。
3、单请求头大小受硬上限约束，超过返回 ErrHeaderTooLarge，且不得把该请求登记进队列。
4、同一连接的在途请求数受硬上限约束，在途只统计已登记但尚未写出的请求；超限返回 ErrPipelineLimit，已排队请求保持原状。
5、同一连接上前一条响应尚未生成、后一条请求已经到达时，后一条请求只能排队等待，不能越过前一条先写响应；写出操作只从队首连续写出已就绪的响应，遇到未就绪立即停止。
6、响应只能登记到已排队且尚未登记响应的请求上；请求不存在返回 ErrRequestNotFound，重复登记返回 ErrResponseAlreadyReady，状态码不在合法范围返回 ErrInvalidResponse。
7、读取请求体不得超过声明的长度，超过返回 ErrBodyOverrun 且读取进度不前进；请求不存在返回 ErrRequestNotFound；读满后才算该请求体处理完毕。
8、请求体尚未读完就登记下一条请求必须拒绝并返回 ErrBodyNotDrained，不能把残留字节算进下一条请求；补救方式由调用方读完或关闭连接，不得静默跳过。
9、半关闭只拒绝新请求登记并返回 ErrConnectionHalfClosed，已排队请求与在途请求保持可查询；关闭连接要把未写出的请求计为丢弃，返回丢弃条数与已写出条数。
10、已关闭的连接不再接受登记、登记响应与读体，统一返回 ErrConnectionClosed；连接查询与统计仍要能读出关闭前的累计数量。
11、快照要保存连接状态、请求顺序、每个请求的已读长度与响应就绪标记，恢复后写出顺序与在途计数一致；载荷损坏返回 ErrBadSnapshot 且不破坏现有连接。
12、同一连接上的并发登记与并发写出必须按序结算，不能出现两条请求拿到同一个序号，也不能把后一条响应提前写出。

硬性约束：同一连接的登记、读体、响应登记与写出必须在同一临界区内串行结算，不同连接之间不得互相阻塞；快照必须原子读取，恢复要么全成要么全不成，重启后在途标记与写出顺序不得丢失；在途请求数、单请求头大小与请求体长度都是硬边界，不能靠追加队列绕过。

验收：在包目录执行 go test ./...，仓库自带的十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发登记、半关闭与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
