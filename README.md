# batch53-go-data-crawl-01 / extraction_template_registry

模块路径：`gsb/batch53-go-data-crawl-01`
包名：`task`
实现文件：`extraction_template_registry.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-data-crawl-01` 导入实现）

## 题面

门户站点上周改版后，采集组连续收到两类投诉：同一批商品页里，价格抓到了促销角标，标题抓到了面包屑；更麻烦的是切换模板的那半小时，两台采集机分别按新旧两套选择器解析，报表里同一件商品出现了两条不同价格的记录。值班同学想回滚，才发现上一版已被清理，只能手改选择器。问题落在模块 gsb/batch53-go-data-crawl-01 的 extraction_template_registry.go，包名 task，类型 ExtractionTemplateRegistry：每个站点维护自己的模板版本，版本从草稿进入灰度，验证后再转正式；同一站点同一时刻只认一个正式版本，灰度版本不对外提供正式解析，失败时只切回上一正式版本，失败版本留档继续排查。

关键方法签名保持如下：

NewExtractionTemplateRegistry(cfg RegistryConfig) *ExtractionTemplateRegistry
SetNow(now time.Time)
CreateTemplate(spec TemplateSpec) (Template, error)
Publish(site, version string) error
Canary(site, version string, trafficPercent int, hitRate, missingRate float64) (CanaryRun, error)
Validate(site, version string) (bool, error)
Activate(site, version, reason string, force bool) error
Rollback(site, reason string) (string, error)
Resolve(site string) (Template, error)
Query(site string) ([]Template, error)
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 站点或版本号为空白时创建模板直接拒绝，分别返回 ErrInvalidSite 与 ErrInvalidVersion，被拒绝的请求不留下任何版本。
2. 选择器列表为空返回 ErrEmptySelectors；站点下的选择器条数超过配置上限返回 ErrSelectorLimit，超限的模板不得落库。
3. 同一站点同一版本号重复创建返回 ErrDuplicateVersion；站点累计版本数（含已退役）达到上限返回 ErrVersionLimit。
4. 新建模板处于草稿态；只有草稿能通过发布进入灰度，重复发布或从灰度再次发布返回 ErrInvalidState，版本不存在返回 ErrVersionNotFound。
5. 灰度只接受处于灰度态的版本，流量比例为 0 或超过 100 返回 ErrInvalidTraffic，命中率与缺失率越界返回 ErrInvalidRate；每次运行记录流量、命中率、缺失率与是否通过，最新一次运行决定该版本是否算验证通过。
6. 灰度未达到配置的最低流量比例、命中率不足或缺失率过高时，激活返回 ErrNotCanaryVerified；只有管理员标记强制激活才可越过，强制激活必须带非空原因，否则返回 ErrForceReasonRequired。
7. 激活完成时把该站点原来的正式版本置为退役，并把新版本置为正式；再次激活同一个正式版本按幂等成功处理，不产生第二条激活记录。
8. 回滚必须带原因，空白原因返回 ErrReasonRequired；没有上一正式版本返回 ErrNoRollbackTarget；回滚只把上一正式版本恢复为正式，失败版本保留为退役以便排查，回滚历史有上限。
9. 解析入口只返回正式版本，站点没有正式版本时返回 ErrNoActiveTemplate，站点不存在返回 ErrSiteNotFound；灰度与退役版本不得被解析入口返回。
10. 查询按创建顺序列出站点全部版本，未知站点返回 ErrSiteNotFound；版本标识、状态、选择器、最近一次灰度结果与强制标记都要能读到。
11. 快照保留版本、选择器、激活指针、灰度结果与回滚历史；载荷损坏返回 ErrBadSnapshot 且不得破坏当前注册表；恢复后同一站点不得出现两个正式版本，也不得丢失可回滚的上一版本。
12. 创建、发布、灰度、激活与回滚必须在同一临界区完成；版本数、选择器条数、灰度流量与回滚历史都是硬上限，不能靠追加绕过；重启后激活指针与上一可用版本必须仍在。

硬性约束：并发创建、发布、灰度与激活必须原子，任何时刻同一站点只能有一个正式版本；快照必须原子读取，恢复要么全成要么全不成，重启后激活指针、灰度结论与回滚锚点不得丢失；上述上限都是硬限制。

验收：在包目录执行 go test ./...，十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死；并发与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
