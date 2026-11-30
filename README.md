# batch53-go-data-crawl2-04 / article_body_extractor

模块路径：`gsb/batch53-go-data-crawl2-04`
包名：`task`
实现文件：`article_body_extractor.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-data-crawl2-04` 导入实现）

## 题面

资讯站改版后，正文抽取把推荐位和导航文字一并写进文章，编辑在后台看到的正文开头是菜单；有的页面明明有正文却被判成空稿，另一些页面在模板换版后仍然返回旧模板的边界结果，客服只能逐页人工确认正文从哪里开始。问题落在模块 gsb/batch53-go-data-crawl2-04 的 article_body_extractor.go，包名为 task，类型 BodyExtractor，测试经 gsb/batch53-go-data-crawl2-04 导入。

关键方法签名保持如下：

NewBodyExtractor(cfg ExtractorConfig) *BodyExtractor
SetProfile(site string, profile SiteProfile) error
Extract(page Page, site string) (Article, error)
Candidates(page Page) ([]Candidate, error)
Score(candidate Candidate) (Score, error)
Boundary(candidate Candidate) (Range, error)
SetMinLength(n int) error
SetNoiseHints(hints []string) error
CacheStats() CacheStats
Invalidate(site string) error
Explain(page Page) (ExplainReport, error)
Snapshot() ([]byte, error)
Restore([]byte) error

需要修好的行为：

1. SetProfile 校验站点与长度：站点为空返回 ErrInvalidSite；画像最小长度小于零返回 ErrInvalidProfile；站点画像的最小长度优先于全局默认。SetMinLength 只接受正整数，否则返回 ErrInvalidMinLength。
2. SetNoiseHints 的提示数量设上限，超过返回 ErrTooManyHints；空白提示返回 ErrInvalidHint；提示与站点画像的噪声标签一起生效。
3. Candidates 跳过导航、侧栏、页头页脚、表单与脚本块，也跳过站点画像与全局提示里的噪声标签；候选按文档顺序返回；页面没有节点返回 ErrEmptyPage，全部为噪声时返回空候选而不是报错。
4. 候选块按文本密度、链接密度、标点连续性与同层兄弟一致性评分；链接占比越高总分越低；同分时保留文档顺序靠前的块。
5. 边界从最高分候选向同层干净兄弟扩张，遇到噪声块停止；Range 用起止节点下标表示，块间以换行连接后再计入字数。
6. 多栏布局按阅读顺序合并：先按栏顺序、再按栏内文本流，不把侧栏推荐并进正文。
7. 正文长度达到下限才允许抽取，恰好等于下限也允许，低于下限才拒绝；拒绝时 Extracted 为 false、原因为 below_min、正文为空，不用整页兜底。
8. 候选不足或全部过短时返回 Extracted 为 false、原因为 no_candidates，不把导航文本或整页文本当正文。
9. 站点模板缓存按站点与页面结构指纹区分；同一站点结构指纹变化后旧缓存立即失效，不按 URL 前缀继续命中。
10. 缓存容量设上限并按最近最少使用淘汰；Invalidate 清空该站点缓存，未知站点返回 ErrSiteNotFound；CacheStats 给出条目、命中、未命中与容量。
11. 抽取读取不可变页面快照，调用方之后修改节点不影响已返回的结果；快照保存画像、最小长度、噪声提示与缓存键，恢复后同一页面的边界与正文一致，载荷损坏返回 ErrBadSnapshot。
12. 抽取与缓存更新按站点串行，并发抽取同一页面得到一致正文；缓存容量与噪声提示数是硬上限，按站点与页面分别计数，不能靠追加绕过。

验收：在包目录执行 go test ./...，十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发抽取与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
