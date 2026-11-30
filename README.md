# batch53-go-data-crawl2-02 / hreflang_cluster_ledger

模块路径：`gsb/batch53-go-data-crawl2-02`
包名：`task`
实现文件：`hreflang_cluster_ledger.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-data-crawl2-02` 导入实现）

## 题面

多语言站点改版后，同一篇文章的德语页被搜索引擎当成重复内容，法语页又和英语页抢同一个规范地址。运营复盘发现，页面之间的 hreflang 声明有的只写了一半，有的指向尚未上线的地址，还有两个页面同时声称自己是德语版，值班同学只能手工比对页面清单。问题落在模块 gsb/batch53-go-data-crawl2-02 的 hreflang_cluster_ledger.go，包名为 task，类型 HreflangCluster，测试经 gsb/batch53-go-data-crawl2-02 导入。

关键方法签名保持如下：

NewHreflangCluster(cfg ClusterConfig) *HreflangCluster
Register(page PageRef, locale string, alternates []Alternate) (PageID, error)
Resolve(page PageID) (ClusterID, error)
Canonical(cluster ClusterID, locale string) (PageRef, error)
SetDefault(cluster ClusterID, page PageID) error
DefaultPage(cluster ClusterID) (PageRef, bool)
Merge(a, b ClusterID) (ClusterID, error)
Split(cluster ClusterID, locale string) error
Conflicts(cluster ClusterID) ([]Conflict, error)
PageLocales(cluster ClusterID) (map[string][]PageRef, error)
Snapshot() ([]byte, error)
Restore([]byte) error

需要修好的行为：

1. 页面地址为空、语言标签为空或页面地址重复时拒绝注册，分别返回 ErrInvalidPage、ErrInvalidLocale、ErrDuplicatePage；单页 alternates 数量超过上限返回 ErrTooManyAlternates。被拒绝的页面不得占用簇，也不得留下语言映射。
2. 只有双方互相声明才进入同一簇；单向声明不建立归属，也不改变任何一方所在的簇。
3. 同一语言在一个簇内只能有一个规范页；出现多个候选时保留最早登记的那页，其余记为重复语言冲突；查询簇内不存在的语言返回 ErrLocaleNotFound。
4. x-default 只能指向簇内成员，非成员返回 ErrNotMember；未设置 x-default 或查询的语言缺失时，按主语言规范页兜底返回，但兜底不写回默认页记录。
5. 语言标签统一小写并把下划线换成连字符；只有地区不同的标签视为不同语言，不按主语言自动合并。
6. alternate 指向未登记地址记 foreign 冲突，页面把自己列为 alternate 的闭环记 cycle 冲突；冲突不静默丢弃，只记录而不改变已登记页面的语言归属，也不影响已经成立的簇。
7. Merge 合并两个簇后按语言重新裁决规范页，同一语言仍取最早登记者；合并自身返回 ErrSameCluster，合并后超过单簇页数上限返回 ErrClusterFull 且两边都不变。
8. Split 按语言把页迁入新簇，原簇不再返回该语言；原簇 x-default 若指向被迁走的页则清空，新簇不继承默认页；新建簇超过簇数上限返回 ErrClusterLimit。
9. PageLocales 返回归一语言到页面列表的分组，组内按登记先后排列；簇不存在返回 ErrClusterNotFound。
10. SetDefault 在同一簇内只保留一个默认页，重复设置以后一次为准；DefaultPage 在未设置时返回 false；SetDefault、Split 与 Canonical 对未知簇返回 ErrClusterNotFound。
11. 快照保存簇、语言映射、默认页与冲突；恢复后同一页面的规范页与默认页保持一致；载荷损坏返回 ErrBadSnapshot 且原状态不被破坏。
12. 注册、合并、拆分与规范页裁决按簇串行；簇数、单簇页数、单页 alternates 数与冲突条数都是硬上限，按簇与页面分别计数，不能靠追加绕过。

验收：在包目录执行 go test ./...，十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发注册与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
