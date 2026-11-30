# batch53-go-game-dev2-04 / random_stream_registry

模块路径：`gsb/batch53-go-game-dev2-04`
包名：`task`
实现文件：`random_stream_registry.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-game-dev2-04` 导入实现）

## 题面

联机战斗回放出现分歧：同一场战斗，服务端与客户端从第两百帧开始数值分叉，复现时只要重开一次战斗又会得到另一条序列；美术同学抱怨回滚以后特效随机数被拉回旧值，而战斗结果却仍是回滚前那一份。排查发现掉落、生成与表现三类随机共用一条流，检查点也只记录了一个总计数。问题集中在模块 gsb/batch53-go-game-dev2-04 的 random_stream_registry.go，包名 task，类型 StreamRegistry，这属于缺陷修复。

关键方法签名保持如下：
NewStreamRegistry(maxStreams int) *StreamRegistry
OpenStream(domain, owner string, seed uint64) (StreamID, error)
Fork(parent StreamID, childDomain string) (StreamID, error)
Draw(stream StreamID, n int) ([]uint64, error)
DrawIntn(stream StreamID, n int) (int, error)
Checkpoint(label string) (CheckpointID, error)
Rollback(checkpoint CheckpointID) error
Release(stream StreamID) error
State(stream StreamID) (StreamState, error)
Streams(domain string) ([]StreamInfo, error)
SetDrawCap(stream StreamID, max int) error
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：
1. 领域或归属为空白时开流分别返回 ErrInvalidDomain 与 ErrInvalidOwner；流总数达到上限返回 ErrStreamCap，被拒绝的开流不占用编号。
2. 同一领域同一归属可以开多条流，编号互不相同；Streams 按流编号升序返回该领域的信息，未抽取时计数与抽取次数都为零。
3. 分叉不推进父流：Fork 之后父流计数器与抽取次数保持原值，子流从零开始并记录父流编号；父流不存在返回 ErrStreamNotFound，子领域为空白返回 ErrInvalidDomain。
4. Draw 返回请求条数的值并把计数器推进相应条数；条数非正返回 ErrInvalidCount，流不存在返回 ErrStreamNotFound，已被回滚失效的流返回 ErrStreamInvalid。
5. 每条流可设抽取上限，达到上限后的整次抽取返回 ErrDrawCapReached 且计数器不变，不允许部分抽取或回绕；上限非正返回 ErrInvalidCap。
6. DrawIntn 返回落在区间内的整数并推进一次计数，参数非正返回 ErrInvalidCount，参数等于一时恒为零。
7. 检查点记录当时全部结果流的计数器与集合，Rollback 恢复结果流计数器，使同一输入重放出逐值一致的序列。
8. 检查点之后新建的结果流在回滚后全部失效，对它们抽取返回 ErrStreamInvalid；不存在的检查点返回 ErrCheckpointNotFound，且不改动任何流。
9. 表现流不参与回滚，回滚后继续按自身计数器前进，也不得把值反哺给结果流。
10. 快照保存流表、计数器、检查点与失效标记；恢复后同一序列在同一输入下逐值一致，载荷损坏返回 ErrBadSnapshot 且不改动现有流表。
11. 回滚后重新创建同名同域流不会复用旧流编号，也不继承旧计数器。
12. 父流在分叉之后继续抽取，子流序列不受父流后续消耗影响。

硬性约束：同一流的并发抽取按调用顺序编号，不同流之间互不干扰；每条流的抽取上限是硬顶，耗尽时返回明确错误而不是回绕或复用；快照必须原子读取，恢复要么全成要么全不成，重启后检查点与失效标记不得丢失；流表数量设上限，不得随战斗场次无限增长。

验收：在包目录执行 go test ./...，十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发抽取与重启恢复请自行构造场景核验，只做本地实现，测试经 gsb/batch53-go-game-dev2-04 导入实现。

## 运行方式

在包目录执行：

```bash
go build ./...
go vet ./...
gofmt -l .
go test ./... -count=1
```

题目要求 `go test ./...` 的十五个用例全部通过；不要修改 `tests/` 下的用例、不要跳过、不要按固定输入写死结果。
