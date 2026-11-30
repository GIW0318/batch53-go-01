# batch53-go-sys-virt2-02 / build_cache_keygraph

模块路径：`gsb/batch53-go-sys-virt2-02`
包名：`task`
实现文件：`build_cache_keygraph.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-sys-virt2-02` 导入实现）

## 题面

基础镜像发布新版本后，构建集群同时出现两种相反的故障。一批本该重新编译的层直接命中了旧缓存，产物里混进了上一版基础镜像的文件，线上启动才报配置项不存在；另一批只改了一个被声明为无关的测试文件，整条链却全部重建，构建时间从三分钟涨到四十分钟，队列把夜间发布挤到了早上。清理任务按最久未用删除缓存，又把一条正在构建的链路节点删掉，同一镜像前后两次构建得到了不同的键，跨机器比对时也无法复现。问题落在模块 gsb/batch53-go-sys-virt2-02 的 build_cache_keygraph.go，包名 task，类型 BuildCacheKeyGraph，现有方法都还没有实现。

公开接口保持如下：
NewBuildCacheKeyGraph(opts CacheOptions) *BuildCacheKeyGraph
KeyFor(parentKey, instruction, contextDigest string) string
Plan(steps []BuildStep, ctx BuildContext) (PlanResult, error)
Lookup(key string) (CacheNode, bool)
Commit(step PlannedStep, size int64) (CacheNode, error)
Retain(key string) error
Release(key string) error
Invalidate(key string) (int, error)
Evict(need int64) ([]string, error)
Stats() CacheStats
IgnoreList() []string
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：
1. 步骤为空或指令为空白时 Plan 返回 ErrInvalidInstruction，不产生任何节点，也不改动命中计数。
2. 键必须由父键、指令与上下文摘要共同决定，同一组输入在任何机器上重复计算结果一致，不得把时间戳等易变信息算进去。
3. 上下文摘要只取步骤声明的路径，按路径排序后取文件摘要；未声明的路径不参与，忽略清单要能单独查询。
4. 命中以图中现存节点为准：同键存在即命中，Hits 与 Misses 如实累计，Plan 不得因为命中而重建节点。
5. 层大小超过 MaxLayerSize 时 Commit 返回 ErrLayerTooLarge；节点数达到 MaxNodes 返回 ErrNodeLimit；总字节超过 MaxBytes 返回 ErrCacheFull，三种拒绝都不得留下半个节点。
6. 同一键重复提交按幂等处理，返回原节点，引用计数与字节数都不重复增加。
7. Retain 增加引用计数，Release 减少；对不存在的键返回 ErrKeyNotFound，引用计数不得降到零以下，越界返回 ErrRefUnderflow。
8. Invalidate 删除该键及其全部子孙节点并返回删除数量，子孙按父子关系递归判定；键不存在返回 ErrKeyNotFound。
9. Evict 只淘汰引用计数为零的节点，按需要释放的字节数返回被淘汰的键；可释放量不足时返回已释放的键与 ErrNoEvictable。
10. 构建链上的节点在链释放之前不得被淘汰，即使它比其它节点更旧；淘汰顺序要在快照恢复后延续。
11. Stats 给出节点数、总字节、命中、未命中、失效与淘汰计数，数值必须与实际操作一致，失效与淘汰按被移除的节点数累计。
12. 快照保存键图、引用计数、最近使用次序与命中统计，恢复后查找与淘汰沿用原次序；载荷损坏返回 ErrBadSnapshot 且不破坏当前图。

硬性约束：并发执行 Plan、Lookup、Commit 与 Invalidate 时，读方只能看到完整旧图或完整新图，同一键并发提交只能建出一个节点；节点数、总字节与单层大小都是硬上限，不能靠无限追加绕过；键必须跨机器一致，不得依赖本地路径或当前时间；快照必须原子读取，恢复要么全成要么全不成。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发构建与跨机器复现请自行构造场景核验；只做本地实现。

## 运行方式

```bash
go test ./...
```
