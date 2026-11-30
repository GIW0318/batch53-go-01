# batch53-go-game-render2-02 / command_chunk_recorder

模块路径：`gsb/batch53-go-game-render2-02`
包名：`task`
实现文件：`command_chunk_recorder.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-game-render2-02` 导入实现）

## 题面

赛车关卡切到多通道录制后，画面在阴影通道和主通道之间来回串状态：新开的命令块沿用了上一块改过的深度写入和混合模式，阴影块带着主通道的模板值；资源热更后，已经录好的块仍指向旧资源，提交时整块画黑；空块封住以后还占着队列位置，后面的块编号跟着跳；复用块把声明的基础状态一起清掉，第二帧颜色明显发暗。最让程序组头疼的是两个通道的提交顺序偶尔颠倒，回放里前后景整段错位。问题落在模块 gsb/batch53-go-game-render2-02 的 command_chunk_recorder.go，包名 task，类型 CommandChunkRecorder，测试经 gsb/batch53-go-game-render2-02 导入。

关键方法签名保持如下：

NewCommandChunkRecorder(cfg RecorderConfig) *CommandChunkRecorder
Config() RecorderConfig
BeginFrame() int
RegisterResource(name string, generation uint64) error
BeginChunk(pass string, base StateKey) (ChunkID, error)
SetState(chunk ChunkID, state StateKey) error
BindResource(chunk ChunkID, slot int, res ResourceRef) error
RecordDraw(chunk ChunkID, draw DrawCall) error
EndChunk(chunk ChunkID) (ChunkInfo, error)
Reuse(chunk ChunkID) error
Retire(chunk ChunkID) error
Invalidate(chunk ChunkID, reason string) error
Submit(chunk ChunkID, queue string) error
Stats() ChunkStats
Query(chunk ChunkID) (ChunkState, error)
Snapshot() ([]byte, error)
Restore([]byte) error

需要修好的行为：

1. 通道名必须非空白；基础状态混合模式取零到三、剔除模式取零到二、深度写入为布尔值；非法起点拒绝，不占编号；新块记录所属帧号。每帧块数与总块数都有硬上限，超限请求不创建任何块。
2. 新块只继承 BeginChunk 声明的基础状态，不得沿用上一块的状态；状态修改只对录制中的块生效，非法状态与超过深度上限的修改拒绝且不改写当前状态；基础状态占一层。
3. 资源必须先发布再绑定；槽位必须在范围内，引用名称非空、代际为正。同一槽位可重新绑定，但只保留最后一次；绑定未发布资源或旧代际的引用一律拒绝。
4. 单块命令数有上限，顶点数或实例数非正拒绝；封口后不得再录制、改状态或绑定资源。
5. 空块封口后不进入提交队列，但仍占用块编号直到显式退役；退役只接受已封口、已提交或已失效的块，录制中的块不能直接退役。
6. 提交只接受已封口且含命令的块，队列名必须非空；条件不符时拒绝且块保持封口。提交成功后进入已提交状态并记录队列。
7. 资源引用带代际。提交或复用时若与已发布代际不符，整块标记失效并拒绝操作，不得部分重录、部分提交或只丢几条命令。
8. 只有退役块可以复用；复用只清空命令计数并回到录制状态，声明的 base 与资源引用及其代际保持不变。
9. 提交顺序按块封口顺序而不是录制开始顺序；封口更早的非空块尚未提交时，后面的块提交一律拒绝，不得插队。
10. 失效必须给出非空原因；失效块不得提交或复用，只能退役。统计给出各阶段块数与命令总数。
11. 快照保存帧号、块表、状态、资源代际、提交队列与顺序；恢复后未提交块不得凭空进入已提交状态。载荷损坏返回 ErrBadSnapshot 且不破坏当前块表。
12. 同一块的录制、封口、提交与复用必须串行；不同通道不得共享可变状态。单帧块数、单块命令数、状态深度与槽位数都有界，不能靠追加块绕过。

硬性约束：块录制、封口、提交、复用与资源代际校验共用同一临界区，并发录制不能让两个块拿到同一个编号；快照必须原子读取，恢复要么全部成功要么全部失败，重启后已提交状态与提交队列不得丢失；跨帧复用必须重新校验代际，旧代际不得混入下一帧。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发录制与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
