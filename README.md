# batch53-go-safety-auth2-04 / device_admission_queue

模块路径：`gsb/batch53-go-safety-auth2-04`
包名：`task`
实现文件：`device_admission_queue.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-safety-auth2-04` 导入实现）

## 题面

新设备准入上线第一周，客服和风控同时报障：一位用户在旧手机上点了批准，另一台拿着同一个设备标识的新手机一直卡在待审；一位用户审批通过后换了设备证明材料，激活仍然成功，事后无法判断是哪台机器真的上线；还有一次两位管理员同时对同一条申请点了批准和拒绝，系统里留下了两条相反的结论。问题落在模块 gsb/batch53-go-safety-auth2-04 的 device_admission_queue.go，包名 task，类型 DeviceAdmissionQueue。

关键方法签名保持如下：
NewDeviceAdmissionQueue(cfg QueueConfig) *DeviceAdmissionQueue
SetNow(now time.Time)
Submit(req DeviceSubmission) (AdmissionTicket, error)
Pending(userID string) []AdmissionTicket
TicketOf(requestID string) (AdmissionTicket, bool)
Approve(requestID, approver string) (AdmissionTicket, error)
Reject(requestID, approver, reason string) (AdmissionTicket, error)
ExpirePending(now time.Time) int
Activate(requestID, proofDigest string) (DeviceRecord, error)
SessionAllowed(userID, deviceID string) bool
Revoke(userID, deviceID string) error
UserCounts(userID string) UserCounts
TenantCounts(tenantID string) TenantCounts
PurgeUser(userID string) int
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：
1. 提交校验请求标识、租户、用户、设备标识与证明摘要，任一项空白拒绝；请求标识全局唯一，重复提交同一标识拒绝。
2. 新提交进入待审，记录提交时刻与审批截止时刻，后者为前者加审批有效期；待审列表按提交时刻升序、同一时刻按请求标识升序。
3. 每用户与每租户的待审条数各有硬上限，达到上限拒绝新提交并保留已有待审条目，不得淘汰旧申请。
4. 批准校验审批人非空且请求仍待审；已过期请求按过期结束并报错，已裁决请求再次裁决报错。
5. 拒绝必须给出非空原因，拒绝后该请求结束；同一请求的批准与拒绝并发到达时只能有一个结论，另一个明确报错。
6. 审批过期按当前时刻扫描所有待审请求，截止时刻不晚于当前时刻的请求转为过期并返回条数，已过期请求不得再批准。
7. 只有已批准请求才能激活，激活携带的证明摘要要与提交时逐字比对；待审、已拒绝、已过期、已撤销都不能激活。
8. 激活后设备进入活跃名单并可参与后续会话建立，同一用户同一设备标识已活跃时不得重复激活；每用户与每租户的活跃设备数各有硬上限，超限时保持已批准。
9. 批准只对提交时的请求标识与设备标识生效，重新提交生成新条目，旧结论不得复用到新条目；设备被撤销后再次提交要重新走队列，不继承此前的批准。
10. 撤销移除活跃记录并结束请求，撤销不存在的活跃设备报错；撤销释放活跃名额，历史条目保留但不占用活跃名额。
11. 按用户清理删除该用户的全部请求与活跃记录并返回删除的请求条数，其他用户与租户不受影响。
12. 快照还原请求状态、审批结论、审批人与激活时刻，恢复后会话准入一致；载荷损坏不得破坏现有状态。

硬性约束：提交、批准、拒绝、过期、激活与撤销必须在同一临界区完成，同一请求的并发裁决只能产生一个结论，同一设备的并发激活只能成功一次；待审与活跃名额是硬上限，不能靠重复提交绕过；快照必须原子读取，恢复要么全成要么全不成。

用户在两台设备上使用相同设备标识提交时，两条提交是两个独立条目，批准一条不影响另一条；审批通过后用户在激活前更换设备证明材料，激活按摘要不一致拒绝并保持已批准；活跃设备被撤销后同一标识重新提交不占用历史名额。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死；并发裁决、名额上限与快照恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
