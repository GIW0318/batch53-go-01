# batch53-go-safety-auth-01 / attribute_federation_merger

模块路径：`gsb/batch53-go-safety-auth-01`
包名：`task`
实现文件：`attribute_federation_merger.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-safety-auth-01` 导入实现）

## 题面

周一联调时，同一个账号登录后角色从管理员变成访客：三个来源同时返回角色，最后写入的覆盖了先到的。另一个子公司的登录被已下线来源拖住，取回迟迟不返回导致整次超时。审计追问部门属性来自哪个来源，我们只能给出合并值。还有来源在聚合中途被下线，几分钟后迟到的响应又出现在合并视图里。逻辑落在模块 gsb/batch53-go-safety-auth-01 的 attribute_federation_merger.go，包名 task，类型 AttributeFederationMerger，测试经 gsb/batch53-go-safety-auth-01 导入。

关键方法签名保持如下：

NewAttributeFederationMerger(cfg MergerConfig) *AttributeFederationMerger
Config() MergerConfig
SetNow(now time.Time)
RegisterSource(spec SourceSpec) error
RetireSource(id string) error
Sources() []SourceStatus
Aggregate(req AggregateRequest) (AggregateResult, error)
LastResult(subject string) (AggregateResult, bool)
SourceLast(sourceID, subject string) (SourceOutcome, bool)
Merged(subject string) (MergedView, bool)
PurgeSubject(subject string) error
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 来源登记校验标识与受众非空、优先级在 1 到 100、取回器与签名校验器齐备，重复标识拒绝；总数不得超过来源上限，超限登记不占任何位置。
2. 来源下线后立即退出后续聚合，未知来源或重复下线给出明确错误；下线状态保留在来源列表，不得静默删除，来源列表按优先级与标识升序。
3. 每个响应校验签名、主体、受众、签发与到期时间：校验失败、主体或受众不符、签发晚于当前、超过最大新鲜期或已到期，整个来源本次结论作废。
4. 单源取回超过自身或全局超时只影响该来源，其余来源照常合并；整体结论把超时来源记为缺项，不得让整次聚合失败。
5. 合并按优先级数值小者优先；同一属性冲突时高优先级值进入最终结果并记录来源，合并视图要标出冲突，低优先级值仍保留在该来源明细里备查，不得静默丢弃。
6. 请求列出的必需属性全部出现才算完整；任一缺失时 Complete 为 false，Missing 按属性名升序列出全部缺项，不得用空字符串占位。
7. 最近一次结果、合并视图和每个来源的最近结论都可查；同一主体并发聚合结果一致，缓存写入原子，不能出现一半来源已写入、另一半仍在等待的中间态。
8. 缓存条数不得超过上限，达到上限时淘汰最久未被聚合的主体；按主体清理只删除该主体记录，来源、来源状态和其他主体记录不受影响。
9. 快照包含来源声明、下线状态、缓存结果和每来源最近结论；恢复后来源仍在、缓存可查，载荷损坏返回明确错误且不破坏当前视图。
10. 快照大小有硬上限，超限导出要拒绝并保持现状；恢复也拒绝超限载荷。
11. 来源在聚合中被下线时，迟到结果不得写回合并视图、最近结果或来源结论；属性冲突时最终合并只采用胜出值，落选值只存在于来源明细。

硬性约束：并发与原子性方面，登记、下线、聚合写回、缓存淘汰与清理在同一临界区完成，同一主体并发聚合不得互相覆盖出不同视图，下线与迟到写回之间要有确定先后。快照与重启方面，导出不得看到半更新状态，恢复要么整体成功要么整体失败，重启后来源状态、缓存与缺项结论不得丢失。资源上限方面，来源数、缓存条数、单源超时与快照大小都是硬上限，不能靠无限追加、忽略超时或把超时当成功绕过。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死；并发聚合与快照恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
