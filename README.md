# batch53-go-data-analysis-04

模块路径：`gsb/batch53-go-data-analysis-04`
包名：`task`
源文件：`upsert_visibility_index.go`

## 题面

明细表切到列存后，报表偶发读到已经删掉的行，另一些查询又把刚写的新值看漏。写入侧追查发现，删除后重新写入同一个行键会让旧值复活，长事务开着的时候清理任务把还在用的分段收走了。排障时只能靠猜，核对一遍要停掉整张表的写入。请修复 gsb/batch53-go-data-analysis-04 的 upsert_visibility_index.go 里的 UpsertVisibilityIndex，让提交序号、删除标记和读快照重新一致。

接口签名保持：NewUpsertVisibilityIndex(cfg IndexConfig) *UpsertVisibilityIndex；Begin(txID string) error；Write(txID, key, value string) error；Delete(txID, key string) error；Commit(txID string) (int64, error)；Rollback(txID string) error；OpenSnapshot(seq int64) (ReadSnapshot, error)；CloseSnapshot(snap ReadSnapshot) error；Scan(snap ReadSnapshot) []ScanRow；Get(snap ReadSnapshot, key string) (string, bool)；Cleanup(upTo int64) (int, error)；OldestReader() int64；Commits() int；Export() ([]byte, error)；Restore([]byte) error。扫描结果按行键升序返回。

边界如下。1. 事务标识为空或已有同名事务在途时拒绝开启，分别返回 ErrInvalidTx 与 ErrTxExists。2. 写入与删除只能作用于待提交事务，未知事务或已结束事务返回错误且不改变索引。3. 提交序号全局单调递增，从 1 开始，同一行键以序号最大的提交为准；空索引允许以序号 0 打开快照。4. 读快照固定在打开时的提交序号，之后发生的写入和删除对它不可见；打开快照的序号不能超过当前提交水位，超过返回 ErrInvalidSnapshot。5. 删除后以更大序号重新写入同一行键时，旧快照读到删除态，新快照读到新值，旧值不得复活。6. 最老读者仍持有快照时，清理不得回收其可见分段。7. 清理只回收最老读者水位以下且不再被任何快照引用的分段，与读取并发时要么整段保留要么整段移除，返回实际回收的分段数，清理不得影响当前可见值，被回收的分段不能再次出现在后续扫描里。8. 同一事务重复提交返回首次提交序号，不产生第二条提交记录。9. 回滚后不得留下可见行。10. 单事务写入行数达上限时拒绝新的写入，已暂存写入仍可提交；活跃快照数达上限时拒绝新快照，不驱逐最老快照。11. 快照要包含提交水位、删除向量和读者水位，恢复失败时保持原索引可用，恢复后的提交序号不得小于导出时的水位。12. 并发提交按事务标识串行判定，结果确定且提交序号不重复。

硬约束：提交序号只增不减，任何一次提交都要么完整可见要么完全不可见；清理与读取并发时不能出现半个分段；单分段删除标记数和活跃快照数都是硬上限。并发、清理与恢复都要自行验证，读者水位在对应快照关闭前不得抬升。

验收口径：go test ./... 的 15 条用例全部通过；不得修改测试、跳过用例或按固定输入写死返回值；只在本地实现，交付源码、测试输出和简短说明。

## 运行

```bash
go test ./...
```

## 说明

- 只使用 Go 标准库，不引入第三方依赖。
- 测试位于 `tests/test_upsert_visibility_index_test.go`，覆盖主流程与多数边界。
