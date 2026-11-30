# batch53-go-infra-sre2-02 / shadow_traffic_replayer

模块路径：`gsb/batch53-go-infra-sre2-02`
包名：`task`
实现文件：`shadow_traffic_replayer.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-infra-sre2-02` 导入实现）

## 题面

变更窗口前夜，团队把新版订单服务接上影子流量回放，准备拿生产请求验证一遍再切流量。结果回放把几笔退款请求真的发到了影子库，虽然目标库是只读副本没造成资损；另一个会话在中止以后仍把排队中的请求逐条发出去，报告里还把没跑完的请求写成了成功；重启回放器后，采样标记丢了，已经比对完成的老请求被重新派发，报告里出现两份同名结果。问题定位在模块 gsb/batch53-go-infra-sre2-02 的 shadow_traffic_replayer.go，包名 task，类型 ShadowTrafficReplayer，请修好录制、派发与比对这条链路。

关键方法签名保持如下：

NewShadowTrafficReplayer(cfg ReplayConfig) *ShadowTrafficReplayer
Record(req RecordedRequest) (bool, error)
StartSession(id string, target TargetSpec) (SessionState, error)
Dispatch(sessionID, requestID string) (ReportEntry, error)
Compare(sessionID, requestID string, shadow ShadowResponse) (Diff, error)
Abort(sessionID, reason string) (int, error)
Report(sessionID string) (SessionReport, error)
Status(sessionID string) (SessionState, error)
Pending(sessionID string) (int, error)
Stats() ReplayStats
Snapshot() ([]byte, error)
Restore(data []byte) error

录制阶段按固定采样比例留下请求，回放会话声明目标与只读约束。需要修好的行为：

1. 采样从第一条开始，按到达顺序每 N 条留一条，Record 的布尔返回值表示是否留下；同一请求标识重复录制时沿用第一次的采样结论，不重复计数。
2. 回放只允许只读方法，写方法派发时返回 ErrWriteMethod，计入该会话的拒绝数，且不得占用请求名额。
3. 未录制或已淘汰的请求标识派发返回 ErrRequestNotFound；未派发的请求直接比对返回 ErrNotDispatched。
4. 同一请求在同一会话只允许派发一次，重复派发返回 ErrAlreadyDispatched；并发派发同一请求只能有一个成功。
5. 重复比对返回 ErrAlreadyCompared；比对结果按状态码与响应体分别列出差异字段，字段名使用 status 与 body，完全一致时 Different 为假，会话的差异计数与报告条目同步更新。
6. 会话标识或目标名称为空时启动返回 ErrInvalidSession；会话请求数达到上限后，新的派发返回 ErrSessionLimit，已派发请求的比对不受影响。
7. 会话中止后不再接受新派发，返回 ErrSessionAborted；中止前已经比对完成的结果仍留在报告里。
8. 会话中止时仍处于在途的请求标注为未完成，不得伪造成功结果。
9. 影子目标返回错误状态时按差异记录并保留原始结果，不得自动重试，避免放大副作用。
10. 报告条目数达到上限后，新的比对返回 ErrReportFull，已写入的报告不丢失。
11. 重启恢复后采样标记、会话状态与已派发编号都要在，已确认完成的请求不得重新派发；快照损坏返回 ErrBadSnapshot 且不破坏当前状态。
12. 录制时未采样的请求在回放阶段不会因为再次经过采样而混进来。

硬性约束：派发、比对与中止并发时以会话状态为准，同一请求的派发去重与报告写入必须在同一临界区完成，中止与新派发之间不得出现半条记录；快照必须原子读出，恢复要么全成要么全不成；单会话请求数、并发在途派发数与报告条数都是硬上限，不能靠无限追加绕过。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发派发、中止与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

模块路径为 `gsb/batch53-go-infra-sre2-02`，根包 `task`，用例位于 `tests/`。
