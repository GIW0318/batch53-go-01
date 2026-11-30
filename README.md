# batch53-go-game-render-04 / fracture_chunk_scheduler

模块路径：`gsb/batch53-go-game-render-04`
包名：`task`
实现文件：`fracture_chunk_scheduler.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-game-render-04` 导入实现）

## 题面

攻城战上线后，玩家撞同一面城墙有时炸出两套碎块，有时碎块铺满地面却不消失，帧率越打越低；更糟的是有截图显示整块墙和它的碎块同时出现在画面里。问题落在模块 gsb/batch53-go-game-render-04 的 fracture_chunk_scheduler.go，类型 FractureChunkScheduler，包名 task，测试经 gsb/batch53-go-game-render-04 导入。

现有接口保持如下：NewFractureChunkScheduler(cfg SchedulerLimits) *FractureChunkScheduler；Limits() SchedulerLimits；RegisterChunk(spec ChunkSpec) error；ApplyDamage(chunkID string, amount int) (DamageResult, error)；Fracture(chunkID string) (FractureResult, error)；SpawnDebris(chunkID string, count, lifetimeMs int, nowMs int64) (int, error)；MergePieces(ids []string) (Debris, error)；ExpireDebris(nowMs int64) int；QueryState(chunkID string) (ChunkState, error)；ChunkInfo(chunkID string) (ChunkInfo, bool)；DebrisFor(chunkID string) []Debris；Budget() BudgetReport；Snapshot() ([]byte, error)；Restore(data []byte) error。

需要修好的行为与边界：

1. 块标识为空、血量不为正或体积不为正时登记失败，返回 ErrInvalidChunk，被拒块不占容量。
2. 重复标识返回 ErrDuplicateChunk；子块指向的父块不存在返回 ErrUnknownChunk，父块必须先于子块登记好。
3. 负伤害返回 ErrNegativeDamage，未知块返回 ErrUnknownChunk；零伤害不改变状态也不产生碎块。
4. 伤害按次累加，未达到阈值时状态变为受损并如实反映累计伤害，不生成任何碎块，受损块仍可继续累积伤害。
5. 累计伤害达到阈值时一次性碎裂，按预生成子块生成碎块并把状态改为已碎，结果里给出本次生成数。
6. 同一整体块只允许碎裂一次，已碎之后的伤害只记入统计，不再生成新碎块；再次显式碎裂返回 ErrAlreadyFractured。
7. 碎片数量与寿命都要校验，数量不为正返回 ErrInvalidCount，寿命不为正返回 ErrInvalidLifetime；寿命超过上限按上限截断，到期时刻等于创建时刻加实际寿命。
8. 回收按到期时刻判断，正好到期即回收，未到期的一个不动，回收集合按标识升序返回给查询方，回收后预算剩余同步回升。
9. 合并至少两块同源碎片，不足两块返回 ErrInvalidCount，碎片未知返回 ErrUnknownDebris，跨块合并返回 ErrParentMismatch；合并后体积不超过父块体积，并保留最长剩余寿命。
10. 碎片预算耗尽时延迟生成而不是丢弃伤害，延迟队列按距离排序且有等待时长上限。
11. 父块碎裂后其碰撞与可见性立即失效，子碎块继承的材质与层级不得回写父块状态。
12. 快照保留累计伤害、碎裂阶段、碎片列表与剩余寿命，恢复后不得重复发放碎块；载荷损坏返回 ErrBadSnapshot 且不破坏当前状态；限额零值取对应默认，预算剩余等于上限减现有碎片数。

硬性约束：同一块的并发受击与碎裂必须在同一临界区完成，伤害不得丢也不得重复生成；碎片总数、单帧生成数、物理体数与存活时长是硬上限，不能靠延迟生成无限堆积；查询只返回只读状态，快照必须原子读取，恢复要么全成要么全不成。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发受击与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
