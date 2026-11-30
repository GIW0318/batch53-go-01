# batch53-go-safety-other-05

## 题面

一家云笔记服务把全文检索改成加密索引后，安全团队和客服同时收到反馈：同一个关键词隔天搜出来的文档列表对不上，撤销过的检索令牌仍然能命中新写入的笔记；一个外部审计方拿到令牌后连续查询，泄漏计数一路为零，直到索引被拖走才发现预算从未生效；还有一次索引密钥轮换后，旧令牌被直接判成无效，业务侧的收藏夹全部搜不到东西。请补齐模块 gsb/batch53-go-safety-other-05 的 encrypted_index_warden.go，类型为 EncryptedIndexWarden，把索引登记、关键词条目、检索令牌、撤销与查询预算做成一套可核对的检索账。

需要落地的公开能力：NewEncryptedIndexWarden(WardenConfig) *EncryptedIndexWarden；CreateIndex(name string) error；PutEntry(index, keyword, docID string) error；DeleteKeyword(index, keyword string) error；EntryCount(index, keyword string) (int, error)；IssueToken(index, keyword string, ttl time.Duration, at time.Time) (SearchToken, error)；Search(tokenID string, at time.Time) ([]string, error)；RevokeToken(tokenID string, at time.Time) error；RotateIndexKey(index string) (int, error)；Leakage(index string) (LeakageReport, error)；Snapshot() ([]byte, error) 与 Restore([]byte) error。

边界与故障口径如下：

1. 索引登记：名称去空白后非空，重复返回 ErrIndexExists，索引数超过 MaxIndexes 返回 ErrIndexLimit，各项上限配置为 0 表示不启用该上限。
2. 写入条目：索引必须存在，关键词与文档号非空，重复条目返回 ErrEntryExists；单关键词条目超过 MaxEntriesPerKeyword 返回 ErrEntryLimit，超限拒绝而不淘汰已有条目；检索结果按条目写入先后返回。
3. 令牌签发：关键词必须至少有一条条目，否则返回 ErrKeywordEmpty；有效期必须为正且不超过 MaxTokenTTL，否则返回 ErrInvalidTTL；同一关键词在同一密钥代下重复签发得到同一令牌，重复签发不延长有效期。
4. 检索：过期令牌返回 ErrTokenExpired；有效令牌在有效期内可重复使用，每次成功检索计入查询次数与结果条数。
5. 撤销：撤销不存在的令牌返回 ErrTokenNotFound，重复撤销幂等；撤销后的令牌不得再命中新写入条目，已发出的结果不回收。
6. 查询预算：预算按索引记账，耗尽后拒绝新检索并返回 ErrBudgetExhausted；预算为 0 表示不限制，剩余预算报 -1。
7. 关键词删除：索引必须存在、关键词非空，删除清空该关键词全部条目，重复删除幂等；关键词删除后重新写入，不得复用旧令牌的命中记录。
8. 密钥轮换：初始密钥代为 1，按索引递增密钥代并返回新代；轮换后旧令牌按签发时的代解释、可用到有效期结束，新签发的令牌使用新代。
9. 并发写入与检索不得读到半更新索引：一次检索看到的条目要么全部来自某个完整版本，要么全部来自下一个完整版本，结果中不得出现重复文档号。
10. 快照导出索引、条目、令牌、撤销状态、查询计数与密钥代；恢复后检索结果、预算与撤销状态一致。
11. 快照超过 MaxSnapshotBytes 返回 ErrSnapshotTooLarge，损坏载荷返回 ErrBadSnapshot；单关键词条目数、令牌有效期、查询预算和快照大小都是硬上限，不得静默放宽。

硬约束：并发写入与检索会同时发生，一次检索不得看到半更新索引，撤销与写入的顺序必须能解释；进程重启后凭快照恢复，恢复前后的条目、令牌、撤销状态、查询计数与密钥代必须逐项一致；单关键词条目数、令牌有效期与查询预算都是硬上限，超限一律报错，不得静默淘汰或放宽。

验收口径：go test ./... 的 15 条用例必须全部通过，测试文件不得改动、不得跳过、不得按固定输入写死返回值；并发写入与检索、重启恢复要自行构造场景验证；只做本地实现。

## 模块信息

- 模块路径：`gsb/batch53-go-safety-other-05`
- 包名：`task`
- 源文件：`encrypted_index_warden.go`
- 测试文件：`tests/test_encrypted_index_warden_test.go`

## 运行方式

在模块根目录执行：

```bash
go test ./...
```
