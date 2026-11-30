# batch53-go-app-server2-03 / range_download_resolver

模块路径：`gsb/batch53-go-app-server2-03`
包名：`task`
实现文件：`range_download_resolver.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-app-server2-03` 导入实现）

## 题面

视频客户端切到多区间下载后，播放器偶发花屏与重复字节：同一段内容在一次响应里出现两遍，越界请求返回了半截数据，清晰度切换后正在进行的下载把新区间的字节拼到了旧版本上。还有用户续传时发现文件长度变了却仍然接着写，最终文件校验不过。问题落在模块 gsb/batch53-go-app-server2-03 的 range_download_resolver.go，包名为 task，需要把 RangeDownloadResolver 修好，让区间解析、表示版本与读取三者对得上。

对外接口保持：
NewRangeDownloadResolver(cfg ResolverConfig) *RangeDownloadResolver
Publish(rep Representation, body []byte) error
Open(repID string, opts OpenOptions) (Download, error)
ParseRanges(spec string, length int64) ([]ByteRange, error)
Resolve(downloadID, spec string) (RangePlan, error)
Read(downloadID string, rng ByteRange) ([]byte, error)
Close(downloadID string) error
Representation(repID string) (Representation, bool)
Stats() DownloadStats
Snapshot() ([]byte, error)
Restore(data []byte) error

需要守住的行为与边界：
1. 发布表示时编号与校验值不能为空，长度不能为负，正文长度必须等于声明长度；同一表示的版本只能递增，重发旧版本返回 ErrStaleVersion。
2. 区间规格必须以 bytes 为单位，空规格、空段、数值乱写、起点大于终点都拒绝，分别返回 ErrBadUnit、ErrBadSpec、ErrBadRange。
3. 单次请求的区间条数是硬上限，超过返回 ErrTooManyRanges，整组拒绝而不是只处理前几条。
4. 区间先规范化再合并：重叠与首尾相接的区间合成一段，输出按起点升序，重复覆盖的字节只保留一份。
5. 后缀区间按本表示的当前长度换算，后缀长度超过整段时取整段；开放区间从起点直到末字节。
6. 起点或终点越过表示末尾的区间整组判为不可满足，返回 ErrUnsatisfiable，不返回截断内容；零长度表示上的任何区间同样不可满足。
7. 每个下载在打开时绑定当时的表示版本与长度，之后即使发布了新版本，该下载的区间换算与读取仍使用打开时的版本。
8. 打开时表示必须存在；并发下载数是硬上限，超过返回 ErrDownloadLimit，关闭后名额可复用；未知下载编号返回 ErrUnknownDownload。
9. 读取前必须先解析出计划，未解析返回 ErrNotResolved；读取区间必须完整落在计划内，否则返回 ErrRangeNotPlanned。
10. 关闭只能成功一次，重复关闭与关闭后读取都返回 ErrDownloadClosed。
11. 快照保存表示版本、正文、进行中的下载与已解析计划，恢复后同一编号仍能按原计划读出相同字节；载荷损坏返回 ErrBadSnapshot 且旧状态仍可用。

硬约束：发布的表示、下载的版本绑定与读取共用同一临界区，并发读取不得看到半新半旧的表示；续传打开必须带原表示的校验值，缺失或不一致时按全新下载返回完整内容而不是部分区间；区间条数、单次响应总字节与并发下载数都是硬边界，超限整组拒绝，不截断、不丢弃已有下载。

验收：go test ./... 跑出 15 条用例全绿；不许改测试、跳过或按固定输入写死；并发下载与快照恢复自行验证；只做本地实现。

## 运行方式

```bash
go test ./...
```
