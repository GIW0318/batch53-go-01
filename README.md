# batch53-go-sys-virt-03 / flow_table_evictor

模块路径：`gsb/batch53-go-sys-virt-03`
包名：`task`
实现文件：`flow_table_evictor.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-sys-virt-03` 导入实现）

## 题面

虚拟交换机推送新策略之后，值班同时收到三类告警：同一条五元组流被重复安装，后到的高优先级流把已有流顶掉，但旧流仍在硬件里转发；缓存压力大时，淘汰脚本把一条还在命中的高优先级流删了，低优先级空闲流却留着；策略代际推进后，旧代际流立刻从表里消失，正在匹配的连接全部中断，而不是等下一次查询再重整。复盘发现，匹配键、优先级、超时与策略代际没有放在同一张表里，淘汰只按插入时间排序。问题落在模块 gsb/batch53-go-sys-virt-03 的 flow_table_evictor.go，包名为 task，类型 FlowTableEvictor，测试经 gsb/batch53-go-sys-virt-03 导入。

关键方法签名保持如下：

NewFlowTableEvictor(cfg FlowConfig) (*FlowTableEvictor, error)
SetNow(now time.Time)
Install(spec FlowSpec) (InstallResult, error)
Remove(key FlowKey) error
Flow(key FlowKey) (FlowEntry, bool)
Hit(key FlowKey) (FlowEntry, error)
SetTimeout(key FlowKey, idle, hard time.Duration) error
AdvancePolicy() (uint64, error)
Reorganize() (int, error)
EvictExpired() ([]string, error)
Capacity() FlowCapacity
Stats() FlowStats
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 同一匹配键同一时间只能有一条有效流；空匹配键或匹配字段数超过配置上限的安装请求直接拒绝。
2. 重复安装时，优先级更高者替换已有流并重置命中计数与超时；优先级更低者拒绝；优先级相同时保留先安装的流并拒绝后到者。
3. 流表容量、待重整条目数和淘汰记录数都是硬上限；容量满时新的安装被拒绝并保留现有流，不得淘汰仍在命中的高优先级流。
4. 空闲超时从最后一次命中起算，硬超时从安装起算，两者任一到期即进入可淘汰集合；空闲超时到达后条目先标记为空闲，淘汰时移出，未到期的高优先级流不参与淘汰。
5. 淘汰只在已到期条目中进行，按优先级从低到高排序，同优先级按最久未命中排序；返回的标识顺序必须与实际淘汰顺序一致。
6. 命中未知流返回未找到；命中已过期流返回过期错误并同时淘汰该流；正常命中刷新最近命中时间并累加计数。
7. 超时可按流调整，空闲与硬超时都必须为正；调整只影响目标流，对未知流拒绝。
8. 策略代际每次推进只加一；待重整条目超过配置上限时，代际推进被拒绝并保持原代际。
9. 策略代际推进后，属于旧代际的条目在下一次查询时标记为待重整，不立即删除；重整完成前不参与新流安装的冲突判定。
10. 重整把旧代际条目迁到当前代际并恢复为已安装，返回重整条数；重整不得复活已经淘汰的条目。
11. 快照要包含条目、超时、命中计数和策略代际，恢复后已淘汰流不得复活；载荷损坏返回错误且不破坏当前流表。
12. 安装、命中、淘汰与代际推进必须原子完成，同一匹配键的并发安装只能留下一条有效流；重启恢复后不得出现两条同键有效流。

硬性约束：容量、匹配字段数、待重整条目数与淘汰记录数是硬上限；优先级冲突与同键并发安装必须按到达顺序原子裁决；读取快照时必须看到同一时刻的完整流表，恢复失败不得破坏当前流表。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发安装与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
