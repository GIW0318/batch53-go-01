# batch53-go-infra-sre-02 / region_failover_arbiter

模块路径：`gsb/batch53-go-infra-sre-02`
包名：`task`
实现文件：`region_failover_arbiter.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-infra-sre-02` 导入实现）

## 题面

周一凌晨，订单系统的地域主备演练变成了真事故：主地域延迟飙升，值班同学直接点了强制切换，备地域提升成功，旧主却还在接写入，两个地域同时服务同一分片，账上出现双写冲突；另一位同学连点两次切换，第二次又把刚提升的备地域提升了一遍，令牌乱跳；回滚时有人以为令牌会退回旧值，旧主带着过期令牌继续写。复盘发现，滞后门槛、旧主隔离、流量切换与令牌推进各写各的，分片级串行也没有。问题落在模块 gsb/batch53-go-infra-sre-02 的 region_failover_arbiter.go，包名为 task，类型 RegionFailoverArbiter，测试经 gsb/batch53-go-infra-sre-02 导入。

关键方法签名保持如下：

NewRegionFailoverArbiter(cfg FailoverConfig) *RegionFailoverArbiter
RegisterRegion(region string) error
RegisterShard(spec ShardSpec) error
ReportReplication(shard string, lagMillis LagMillis) error
Assess(shard string, mode FailoverMode) (Assessment, error)
RequestFailover(shard, target, reason string, mode FailoverMode) (SwitchPlan, error)
Promote(shard string) (RoleState, error)
IsolateOldPrimary(shard string) (RoleState, error)
SwitchTraffic(shard, target string) error
Rollback(shard, reason string) (RoleState, error)
AcceptWrite(shard string, token Token) error
Role(shard string) (RoleState, bool)
Stats() Stats
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 地域与分片登记要校验：地域空白返回 ErrInvalidRegion、重复返回 ErrRegionExists；分片标识空白或主备相同返回 ErrInvalidShard，地域未登记返回 ErrInvalidRegion，分片重复返回 ErrShardExists；登记后角色为主备稳定、令牌从一出发，单地域承载的分片数含主备两侧，超限返回 ErrRegionShardLimit。
2. 上报复制位点要校验分片存在且滞后非负：分片不存在返回 ErrShardNotFound，负值返回 ErrInvalidLag；位点写入后角色查询立即可见。
3. 评估可切换性时，计划内模式要求滞后不超过配置门槛，恰好等于门槛仍可切换，超过则报不可切换并给出原因；强制模式不看滞后；模式非法或分片不存在直接报错。
4. 计划内切换请求在滞后超门槛时返回 ErrLagTooHigh，角色与令牌保持原样；原因为空白返回 ErrReasonRequired。
5. 切换目标必须是当前备地域，指向主地域返回 ErrInvalidTarget；模式非法返回 ErrInvalidMode，未知分片返回 ErrShardNotFound。
6. 切换请求一旦受理就进入切换中，令牌递增，返回的计划带目标、模式和新令牌，此时流量仍指向旧主。
7. 提升备地域只能在切换中进行：提升后新主为原备地域、备位为原主，阶段变为新主激活，令牌继续递增，流量仍为空。
8. 隔离旧主只能在提升之后进行，隔离后旧主进入隔离清单，阶段变为旧主已隔离。
9. 流量切换必须发生在角色提交之后，目标必须是当前主地域；未提升就切流量返回 ErrTrafficBeforeRole，目标不符返回 ErrInvalidTarget。
10. 回滚要给出非空原因，只能回到上一稳定角色，回滚后阶段复位为稳定、流量清空；回滚令牌继续递增，不得回退到旧主用过的值。
11. 同一分片已有进行中或已提升的切换时，重复的切换请求返回首次结果，不重复提升、不再递增令牌；已隔离的旧主不会自动恢复为主。
12. 强制切换可以放宽滞后门槛，但旧主仍必须隔离；新主激活后，携带低于当前令牌的写入一律返回 ErrStaleToken，旧主不得继续生效。

硬性约束：同一分片同一时间最多一个主角色，切换请求按分片串行执行；防双主令牌随每次角色变更单调递增，任何路径都不能回退；切换记录数与待隔离主数都是硬上限，达到上限时拒绝新的切换请求并保留现有角色；快照要包含角色、令牌、滞后水位与隔离清单，恢复后令牌不得回退、已隔离主不得自动恢复为主；快照必须原子读取，恢复要么全成要么全不成。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；强制切换、重复请求与回滚令牌请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
