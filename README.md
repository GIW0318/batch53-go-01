# batch53-go-game-render2-05 / mesh_quantization_codec

模块路径：`gsb/batch53-go-game-render2-05`
包名：`task`
实现文件：`mesh_quantization_codec.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-game-render2-05` 导入实现）

## 题面

网格资产换成量化包后，远山接缝出现一层台阶，岩石法线像被抹平；同一份网格重新编码一次，顶点数没变，高光位置却偏了；索引块损坏时，加载器跳过坏三角形继续画，破面混在正常网格里；解码缓存满后再取同一顶点，位置又变了一点；把误差上限调到零，画面反而更糊。程序组在编辑器里逐块对比，发现编码头、块表和缓存各说各话。问题落在模块 gsb/batch53-go-game-render2-05 的 mesh_quantization_codec.go，包名 task，类型 MeshQuantizer，测试经 gsb/batch53-go-game-render2-05 导入。

关键方法签名保持如下：

NewMeshQuantizer(cfg CodecConfig) *MeshQuantizer
Config() CodecConfig
RegisterMesh(mesh MeshSpec) (MeshID, error)
SetQuantization(mesh MeshID, bits QuantBits) error
SetErrorBound(mesh MeshID, bound float64) error
Encode(mesh MeshID) (EncodedMesh, error)
Decode(mesh MeshID, chunk int) (Chunk, error)
Seek(mesh MeshID, vertex int) (Vertex, error)
ChunkStats(mesh MeshID) ([]ChunkInfo, error)
SetCacheLimit(n int) error
CacheStats() CodecCacheStats
Invalidate(mesh MeshID) error
Validate(mesh MeshID) ([]Violation, error)
Snapshot() ([]byte, error)
Restore([]byte) error

需要修好的行为：

1. 网格名称必须非空白且唯一；顶点数至少为一且不超过上限；索引总数必须是三的倍数，每个索引都落在顶点范围内，索引越界返回 ErrInvalidIndex；所有属性分量必须有限；任一非法整条拒绝，不占编号。
2. 网格总数、块大小、缓存块数与属性位数都有上限。量化位数逐属性设置，取值不低于二且不超过配置上限，留零表示沿用当前值，位数越低编码越紧凑；修改位数后旧编码立即作废，必须重新编码才能解码、查询或校验。
3. 误差上限必须有限且不小于零。上限为零时按无损处理，不得再做有损取整；上限为正时必须能在当前位数下达到，达不到就整次拒绝编码，不得返回一个超出上限的近似结果。
4. 编码按块大小切分顶点，尾块可以不满；编码头给出块数、顶点数、字节数、当前误差上限与是否无损，同一参数重复编码结果完全一致。
5. 解码某块只返回该块的顶点，以及三个索引都落在该块内的三角形，三角形顺序与原网格一致，索引保留原编号；块号越界返回 ErrChunkOutOfRange。
6. 索引块损坏时整块标记为不可解码，不得跳过坏索引继续返回剩余三角形，也不得把半块数据交给调用方。
7. Seek 只解码目标顶点所在的块，顶点号越界返回 ErrVertexOutOfRange；解码出的每个分量与原始值之差不得超过当前误差上限。
8. 解码缓存按最近最少使用淘汰，上限可设为零关闭缓存；淘汰只影响缓存条目，不改变编码块内容，重新解码同一顶点必须得到相同的值。
9. ChunkStats 逐块给出顶点数、三角形数、字节数、损坏标记与是否在缓存中，合计必须与网格一致；未编码时查询返回 ErrNotEncoded。
10. Validate 解码全部块并逐属性报告超出误差上限的分量，全部达标时返回空列表；Invalidate 清掉编码与缓存并允许重新编码；未知网格返回 ErrMeshNotFound。
11. 快照保存编码头、块表、量化参数、缓存上限与缓存键，恢复后同一顶点的解码结果与快照前完全一致；载荷损坏返回 ErrBadSnapshot 且不破坏当前编码。同一网格的编码、解码与缓存更新必须串行，缓存上限与单块顶点数都是有界值。

硬性约束：同一网格的编码、解码、校验与缓存更新共用同一临界区，不同网格可以并行；快照必须原子读取，恢复要么全部成功要么全部失败，重启后量化参数、块表与误差上限不得丢失；块大小、缓存块数与属性位数都是硬上限，不能靠追加块绕过。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发解码与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
