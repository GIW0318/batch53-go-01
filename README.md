# batch53-go-data-crawl2-03 / page_asset_policy

模块路径：`gsb/batch53-go-data-crawl2-03`
包名：`task`
实现文件：`page_asset_policy.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-data-crawl2-03` 导入实现）

## 题面

采集集群上线资源拦截后，首页图片不再加载，正文抽取却开始整页失败；运维临时放开全量加载，第二天发现所有站点的策略都被改成了全量，关键样式文件在摘要校验失败后仍被当作正常缓存复用。问题落在模块 gsb/batch53-go-data-crawl2-03 的 page_asset_policy.go，包名为 task，类型 AssetPolicy，测试经 gsb/batch53-go-data-crawl2-03 导入。

关键方法签名保持如下：

NewAssetPolicy(cfg PolicyConfig) *AssetPolicy
SetPolicy(site string, policy SitePolicy) error
Decide(site, url string, kind AssetKind) (Decision, error)
MarkCritical(site string, urls []string) error
Verify(site string, loaded []LoadedAsset) (IntegrityReport, error)
Fallback(site, reason string) (LoadPlan, error)
Stats(site string) (AssetStats, error)
Reset(site string) error
Query(site string) (SitePolicy, error)
Snapshot() ([]byte, error)
Restore([]byte) error

需要修好的行为：

1. SetPolicy 校验站点与规则：站点为空返回 ErrInvalidSite；规则条数超过单站点上限返回 ErrTooManyRules；空域名或空路径返回 ErrInvalidRule；非法资源类型返回 ErrInvalidKind。换策略时保留已标记的关键资源与既有统计。未知站点查询返回 ErrSiteNotFound。
2. 判定按资源类型、域名与路径三类拦截：命中类型记 blocked_kind，命中域名（含子域）记 blocked_domain，命中路径前缀记 blocked_path，放行记 allowed；判定收到非法资源类型返回 ErrInvalidKind。
3. 关键资源清单里的地址即使命中拦截规则也必须加载，拦截只作用于非关键资源；判定不得因为地址关键就跳过策略校验之外的其他边界。
4. MarkCritical 校验地址非空与数量上限，重复标记幂等且不重复计数；未知站点返回 ErrSiteNotFound。
5. 加载完成后按声明摘要逐项校验关键资源；缺失、摘要不符或加载超时都算未通过，Verify 返回 ErrCriticalMissing，报告中分别列入缺失、摘要不符与超时三组。声明了摘要的地址同样视为关键资源。
6. 摘要不符按缺失处理并触发全量回退，不把旧缓存副本当作通过；校验失败不能只记一条日志就继续抽取。
7. Fallback 必须带原因，原因空白返回 ErrReasonRequired；回退返回当前页面的全量加载计划，模式为 LoadFull 且要求重新加载。
8. 回退只对当前页面生效，不改变站点策略；回退后仍缺关键资源时返回明确失败而不是继续抽取。
9. 回退次数按站点累计并设上限，超过上限返回 ErrFallbackLimit，计数不再增加，已成功的页面不受影响。
10. Stats 汇总判定次数、放行数、拦截数、关键资源数、回退次数、校验次数与失败次数；Reset 清空该站点全部状态，未知站点返回 ErrSiteNotFound。
11. 快照保存策略、关键清单、校验结果与回退计数；恢复后同一地址的拦截决定与各项计数一致；载荷损坏返回 ErrBadSnapshot 且原状态不被破坏。
12. 策略变更与页面加载按站点串行，并发判定只能看到完整的旧策略或完整的新策略；单站点规则数、关键资源数与回退次数都是硬上限，不能靠追加绕过。

验收：在包目录执行 go test ./...，十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发判定与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
