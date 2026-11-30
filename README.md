# batch53-go-safety-auth2-02 / scope_upgrade_journal

模块路径：`gsb/batch53-go-safety-auth2-02`
包名：`task`
实现文件：`scope_upgrade_journal.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-safety-auth2-02` 导入实现）

## 题面

客户端授权范围升级最近很不太平：运营给财务类应用追加报销范围时，确认页的新增条目里混着早就同意过的范围，确认完却发现实际生效集合比页面少；另一位用户点了拒绝，原先已同意的范围被一起清空，登录后连基础资料都读不到；还有一次同一个升级请求被网关重放，同意版本连跳两级，审计里的版本号和实际集合对不上。问题落在模块 gsb/batch53-go-safety-auth2-02 的 scope_upgrade_journal.go，包名 task，类型 ScopeUpgradeJournal。

关键方法签名保持如下：
NewScopeUpgradeJournal(cfg JournalConfig) *ScopeUpgradeJournal
SetNow(now time.Time)
SetClientActive(clientID string, active bool) error
Authorize(req GrantRequest) (GrantState, error)
RequestUpgrade(req UpgradeRequest) (UpgradeState, error)
Diff(requestID string) ([]string, error)
Confirm(userID, clientID, requestID string) (UpgradeState, error)
Reject(userID, clientID, requestID, reason string) (UpgradeState, error)
Revoke(userID, clientID string, scopes []string) (GrantState, error)
Scopes(userID, clientID string) (GrantState, bool)
History(userID, clientID string) []ConsentVersion
PendingUpgrades(userID, clientID string) []UpgradeState
PurgeClient(clientID string) int
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：
1. 首次授权校验用户、客户端与范围集合；空白用户或客户端、空集合、空白范围、重复范围、超范围条数都拒绝，同一组合重复首次授权报错。
2. 首次授权成功后生成版本一，范围按稳定顺序保存，查询返回当前生效集合与版本。
3. 升级请求校验标识、用户、客户端与范围集合；未授权组合、空白标识、空集合、重复范围都拒绝，请求标识全局唯一。
4. 升级请求只对尚未同意的范围计差，确认页只展示新增；已同意部分只作审计对照，不进入确认。
5. 升级后集合超过每份授权的范围条数上限时整单拒绝，不得先扩再裁，当前生效集合保持不变。
6. 同一用户与客户端的待确认升级有数量上限，达到上限拒绝新请求并保留已有待确认条目。
7. 同意版本历史有保留上限；历史已满时新升级被拒绝，集合不变；撤销不受此限，写新版本时淘汰最旧历史。
8. 确认时按已提交集合重新计算新增，只并入真正新增范围；并集仍超范围上限或历史已满时整次确认被拒绝，请求保持待确认。
9. 确认成功后范围并集按稳定顺序保存，同意版本加一，历史追加一条升级记录；确认时没有可新增范围则请求按已关闭结束，集合与版本不变。
10. 拒绝必须给出非空原因，拒绝后请求结束，原先已同意的范围与同意版本保持不变，不得因为这次拒绝清空集合。
11. 撤销只能移除已授予范围，含未授予范围时整次拒绝；成功后版本加一，允许撤到空。
12. 按客户端清理删除其全部授权、请求、待确认与历史并返回授权条数；快照要还原集合、同意版本与历史顺序，载荷损坏不得破坏现有状态。

硬性约束：同一用户与客户端的确认、拒绝与撤销必须在同一临界区完成，两个并发升级请求要串行结算，后到者按已经提交的集合重新计算差量，最终版本只能加一次；待确认升级被确认期间不得读到半更新的集合；范围条数、待确认条数、同意版本保留数都是硬上限。

升级请求同时包含已同意范围与新增范围时，页面只展示差量，拒绝后原集合保持不变；客户端在升级待确认期间被停用，已提交请求在确认时按停用处置，不影响已生效集合，重新启用后可重新提交；用户撤销部分范围后，同一范围再次升级生成新的同意版本，不复用撤销前的版本号。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死；并发确认、串行结算与快照恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
