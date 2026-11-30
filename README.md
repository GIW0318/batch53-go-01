# batch53-go-data-crawl-02 / feed_poll_ledger

模块路径：`gsb/batch53-go-data-crawl-02`
包名：`task`
实现文件：`feed_poll_ledger.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-data-crawl-02` 导入实现）

## 题面

内容聚合服务切到新的轮询器后，运营连续两天看到同一篇稿件被反复回填：源站只改了页脚时间，采集侧把它当成新条目重新入库；另一家源站删掉的条目在第二天又出现在列表里，还带着旧的发布时间；还有一次源站超时，轮询器把这一轮当成成功，游标被往前推，恢复后中间那段条目再也没补回来。问题落在模块 gsb/batch53-go-data-crawl-02 的 feed_poll_ledger.go，包名 task，类型 FeedPollLedger：每个订阅源维护自己的条目账本、删除墓碑、轮询游标与下次到期时刻，发布时间只用于排序，更新时间变化才算内容更新。

关键方法签名保持如下：

NewFeedPollLedger(cfg LedgerConfig) *FeedPollLedger
SetNow(now time.Time)
RegisterFeed(cfg FeedConfig) error
Poll(feedID string, items []FeedItem, fetchErr error) (PollResult, error)
UpsertEntry(feedID string, item FeedItem) (UpsertResult, error)
Tombstone(feedID, guid string, at time.Time) error
Since(feedID string, after time.Time) ([]Entry, error)
Backfill(feedID string, window time.Duration) ([]Entry, error)
Due() []string
Query(feedID string) (FeedState, error)
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 源标识为空白返回 ErrInvalidFeed，重复注册返回 ErrDuplicateFeed；轮询间隔不为正或最大退避小于基础间隔返回 ErrInvalidBackoff，回填窗口为负返回 ErrInvalidWindow。
2. 源数量达到上限返回 ErrFeedLimit；条目数、单次拉取条数与墓碑数分别超过上限返回 ErrEntryLimit、ErrBatchLimit 与 ErrTombstoneLimit。
3. 条目标识为空白返回 ErrInvalidGUID；缺少发布时间返回 ErrMissingPublished；更新时间早于发布时间按时间倒流返回 ErrTimeRegression；整批校验失败时不得写入任何条目或推进游标。
4. 标识首次出现算新增，更新时间变新算更新，更新时间不变或回退但标识未变算已见条目，计入跳过且不重新回填。
5. 游标只在新增或更新被接受后前进，发布时间只参与排序与回填顺序，不改变游标。
6. 新增、更新与墓碑写入必须在同一临界区完成，并发轮询不得让同一标识产生两条条目或让条目数突破上限。
7. 源删除条目要写墓碑并从正常视图移除；墓碑在回填窗口内阻止同一标识复活，超出窗口后同标识重新出现按新条目处理。
8. 墓碑数量达到上限返回 ErrTombstoneLimit；对不存在的条目写墓碑返回 ErrEntryNotFound。
9. 增量查询返回更新时间晚于给定时刻的存活条目，按更新时间升序、同一时刻按标识升序；回填返回窗口内见过的存活条目，按发布时间降序、同一时刻按标识升序，窗口非法返回 ErrInvalidWindow。
10. 到期查询返回已到下次轮询时刻的源，按到期时刻升序、同一时刻按源标识升序；成功轮询按源间隔安排下次到期。
11. 轮询失败只推进退避时间，不推进源游标，也不改动已有条目；失败次数累积，成功一次后恢复正常间隔。
12. 快照保留源配置、游标、条目、墓碑与下次到期时刻；载荷损坏返回 ErrBadSnapshot 且不得破坏当前账本；恢复后已见条目不得被重新当作新增回填。

硬性约束：轮询、条目写入与墓碑记录必须原子，并发轮询不得重复创建条目，也不得让条目标识与墓碑同时存在；快照必须原子读取，恢复要么全成要么全不成，重启后游标、墓碑与下次到期时刻不得丢失；源数、条目数、单批条数、墓碑数与退避上限都是硬限制。

验收：在包目录执行 go test ./...，十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死；并发轮询与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
