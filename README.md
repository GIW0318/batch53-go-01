# batch53-go-data-analysis2-05

- 模块路径：gsb/batch53-go-data-analysis2-05
- 包名：task
- 实现文件：entity_resolution_ledger.go
- 测试目录：tests/test_entity_resolution_ledger_test.go

## 题面

主数据平台合并客户时，同一个手机号在三个来源里被拆成三个人；人工接受一条相似度很低的候选对后，整组客户被错误合并；拆分一个错误实体之后，原先通过传递关系连起来的记录又在下一轮合并里被拉回一起。数据治理同学复核后确认，问题集中在阈值、拆分后的闭包与并发接受这三处，来源记录本身并没有缺失。落点在模块 gsb/batch53-go-data-analysis2-05 的 entity_resolution_ledger.go，类型 EntityResolutionLedger，负责候选配对、合并拆分与传递闭包。

模块对外至少提供以下入口：NewEntityResolutionLedger(cfg LedgerConfig) *EntityResolutionLedger、AddRecord(record Record) error、Candidates(blockKey string) ([]Pair, error)、Match(pairID string, accept bool) error、Merge(entityA, entityB string) (Entity, error)、Split(entityID string, records []string) error、EntityOf(recordID string) (string, error)、Pair(pairID string) (Pair, bool)、Entities() []Entity、Snapshot() ([]byte, error) 与 Restore(data []byte) error。

边界与口径如下：
1. 记录按阻塞键分组，只与同组内已有记录生成候选对；新记录与每条已有记录各成一对，已有记录在左、新记录在右，候选对按生成顺序返回。
2. 候选对评分按字段完全一致计分，再按字段权重加权平均；未配置权重的字段按等权处理，两侧字段名取并集。
3. 低于阈值的候选对不能进入合并，接受时整条操作拒绝。
4. 接受候选对后按并查集合并两侧实体，实体保留全部记录与全部来源，合并后两侧记录指向同一实体。
5. 拒绝候选对只改变该对状态，不改变任何实体；已处理的候选对再次处理必须拒绝。
6. 拆分把列出的记录移出原实体，每条记录成为独立实体；原实体保留其余记录，若没有剩余记录则不再存在。
7. 拆分后要重新计算受影响配对的传递闭包，不能让已经拆开的记录经由旧关系再次自动合并。
8. 同一对并发接受只能合并一次；恢复后实体关系不能出现环路。
9. 记录编号与实体编号全局唯一，同一记录不能同时属于两个实体，实体来源去重后排序；记录数、候选对数与实体数都有上限，超限拒绝，不留下半条记录。
10. 快照保存记录、候选对状态、实体与版本；恢复后不能丢失记录，实体编号与记录归属必须保持一致。
11. 合并未知实体、合并同一实体、拆分不属于该实体的记录都要拒绝。

并发与恢复要求：同一候选对的接受只能生效一次，合并与拆分以实体版本为准，拆分期间新到的接受不能把刚拆开的记录又并回去；快照恢复后并查集不能有环路，记录归属必须与快照一致。实体编号由账本统一分配，调用方只依赖 EntityOf 的结果，合并与拆分后都要能按记录反查实体。实现只使用标准库。验收：go test ./... 的 15 条用例必须全部通过，不得修改或跳过用例、不得按固定输入写死结果；并发与重启自行验证。

## 运行

```
go test ./... -count=1
```
