# batch53-go-safety-auth-03 / agent_key_custodian

模块路径：`gsb/batch53-go-safety-auth-03`
包名：`task`
实现文件：`agent_key_custodian.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-safety-auth-03` 导入实现）

## 题面

运维同学在跳板机上做紧急排障时，签名请求被连续放行，事后审计发现其中一条请求指向的并不是这把密钥登记的目标；另一位同事在确认窗口关闭的同一刻点了确认，同一请求留下了两条签名记录；还有一把密钥被撤销后，挂起队列里的请求仍然完成了签名。复盘结论是准入只看密钥是否存在，没有把有效期、目标绑定、确认策略和签名次数放在一起判定，挂起请求也缺少唯一结论。逻辑落在模块 gsb/batch53-go-safety-auth-03 的 agent_key_custodian.go，包名 task，类型 AgentKeyCustodian，测试经 gsb/batch53-go-safety-auth-03 导入。

关键方法签名保持如下：

NewAgentKeyCustodian(cfg CustodianConfig) *AgentKeyCustodian
Config() CustodianConfig
SetNow(now time.Time)
LoadKey(spec KeySpec) error
RevokeKey(keyID string) error
Keys() []KeyInfo
Submit(req SignRequest) (SignDecision, error)
Confirm(requestID string) (SignDecision, error)
Deny(requestID, reason string) (SignDecision, error)
SignCount(keyID string) (int, error)
Pending() []PendingRequest
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 加载密钥校验标识、目标列表与生命周期；目标不能为空、不能重复、不能为空白，到期不得早于生效；密钥总数有上限，重复标识拒绝。
2. 列出密钥时给出当前状态与累计签名次数，状态分为有效、未生效、已过期、已撤销，已撤销不得回退。
3. 签名请求校验请求标识、密钥标识、目标与载荷；请求标识在全部请求中唯一，空标识直接拒绝。
4. 密钥过期、尚未生效或已撤销时一律不签名；目标必须与登记目标逐字匹配，禁止前缀、通配与大小写折叠。
5. 请求带转发链时，链上每个目标都要与登记目标逐字匹配，任何一跳不匹配即拒绝。
6. 不需要确认的请求立即签名，签名结果稳定且不含任何私钥材料；签名成功后该密钥计数增加，返回值要能对应到原请求。
7. 需要确认的请求进入挂起队列，返回挂起结论与确认截止时刻，截止时刻为当前时刻加确认等待时间；确认窗口内确认只完成一次签名，重复确认返回已非挂起。
8. 确认截止之后到达的确认返回过期结论并附带超窗错误，且不得签名；确认窗口结束与确认同时发生时也要给出可判定结论，最多只签名一次。
9. 拒绝挂起请求要记录原因并停止后续确认；同一请求重复提交且内容一致时幂等，返回原结论与同一签名，不得重复计数。
10. 同一请求标识携带不同内容时拒绝；单密钥签名次数与挂起请求数有硬上限，达到上限的新请求明确拒绝且不占用名额。
11. 撤销密钥后不得再签名，挂起请求不得继续完成；快照要保留密钥、计数、挂起请求与历史结论，恢复后确认与计数保持一致，载荷损坏或超限不得破坏现有状态。

硬性约束：并发与原子性方面，提交、确认、拒绝与撤销必须在同一临界区完成，同一请求的并发提交只能产生一次签名，确认与撤销并发时要有确定先后，撤销后不得再写出新的成功结论。快照与重启方面，导出不得看到半更新的密钥表或挂起队列，恢复要么全成要么全不成，重启后密钥状态、签名计数与挂起截止时刻不得失真。资源上限方面，密钥数、单密钥签名次数、挂起请求数与确认等待时间都是硬上限，不能靠无限排队或重复提交绕过。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死；并发提交、确认与快照恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
