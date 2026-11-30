# batch53-go-data-analysis2-02 / funnel_attribution_engine

模块路径：`gsb/batch53-go-data-analysis2-02`
包名：`task`
实现文件：`funnel_attribution_engine.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-data-analysis2-02` 导入实现）

## 题面

增长团队复盘时发现，漏斗看板的支付人数比订单系统少三成，运营据此砍掉一版投放。排查发现，同一用户在落地页连续刷新，第一步被记成推进四次；浏览、加购、支付三个埋点分散在不同服务，支付事件先到、浏览后到，后到的浏览把链路卡在第一步；还有用户隔夜回来，看板把第二天完成的支付算进前一天的连续浏览。服务重启后，已归因的步骤全部回到零，重复投递的事件也被重计。落点在模块 gsb/batch53-go-data-analysis2-02 的 funnel_attribution_engine.go，包名 task，类型 FunnelAttributionEngine，测试经 gsb/batch53-go-data-analysis2-02 导入，负责漏斗定义、事件摄取、步骤归因、会话切分与快照恢复。

关键方法签名保持如下：NewFunnelAttributionEngine(config EngineConfig) *FunnelAttributionEngine；SetNow(now time.Time)；DefineFunnel(funnel FunnelSpec) error；Ingest(event Event) error；Snapshot(funnelID string, window Window) (FunnelResult, error)；UserPath(userID, funnelID string) ([]StepHit, error)；Reset(funnelID string) error；Stats(funnelID string) (Stats, error)；Funnel(funnelID string) (FunnelSpec, bool)；Funnels() []string；Watermark(funnelID string) (time.Time, error)；SnapshotState() ([]byte, error)；Restore([]byte) error。

需要修好的行为：

1. 定义漏斗先去掉漏斗与步骤标识首尾空白，漏斗标识为空、步骤少于两步、步骤标识为空或重复、步骤数超限都拒绝；同一标识重复定义报错且失败不占用标识。
2. 漏斗总数按配置上限硬顶，未配置用默认值；超限定义整笔拒绝；漏斗标识列表按升序返回。
3. 摄取要求事件、用户、漏斗、步骤四个标识非空白且时刻非零；漏斗必须已定义、步骤必须属于该漏斗，否则整条拒绝。
4. 事件按标识去重：同一标识重复摄取幂等成功，事件条数、命中数与水位不变，重复次数计入统计。
5. 乱序事件在允许延迟内回填：晚到事件不早于水位减允许延迟，就按时刻重排后参与归因；更早的整条拒绝，不写入也不改变水位。
6. 水位取该漏斗已接受事件的最大时刻，只增不减；被拒绝的迟到事件不影响水位。
7. 同一用户事件先按时刻排序，时刻相同再按标识排序；同一步骤只保留首次命中，重复命中不再计数。
8. 会话按空闲超时切分：相邻事件间隔超过配置的超时即进入新会话，跨会话不能连续计步，新会话只有从第一步重走才可能推进。
9. 步骤顺序必须严格前进：同一会话内只有紧接当前进度的下一步骤才算推进，跳步与回退到早前步骤的事件都不计入后续步骤。
10. 结果按窗口左闭右开过滤，只统计命中时刻在窗口内的命中；各步给出人数与相对上一步的流失，首步流失为零、人数为总量，末步人数为转化人数；窗口起止为零或起点不早于终点都拒绝。
11. 用户路径返回该用户按时刻升序的命中，带步骤、事件标识与会话序号；漏斗未知报错，用户没命中返回空列表。
12. 重置只清空该漏斗的事件、命中、重复计数与水位，保留定义，未知漏斗报错；快照保存定义、事件、重复计数与水位，恢复后同一窗口归因一致；损坏载荷拒绝且不覆盖当前状态。

硬性约束：定义、摄取、重置与结果读取在同一临界区内完成，同一事件标识并发摄取只能留一条；水位与命中在并发下不得回退；快照原子读取，恢复要么全成要么全不成，重启后命中、重复计数与水位不得丢失；漏斗数、步骤数与单漏斗事件数都是硬上限。

验收：在包目录执行 go test ./...，十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发摄取与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
