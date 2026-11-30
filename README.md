# batch53-go-data-crawl2-01 / pdf_page_router

模块路径：`gsb/batch53-go-data-crawl2-01`
包名：`task`
实现文件：`pdf_page_router.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-data-crawl2-01` 导入实现）

## 题面

某内容平台把合同 PDF 接入抽取流水线后，客服连续报来三类问题：带完整文字层的合同被整份送去图像识别，识别费用翻倍；扫描件的页面在结果里错位，第三页的内容跑到了第一页前面；页数预算用完后整份文档从结果里消失，运营无法判断缺的是哪几页。问题落在模块 gsb/batch53-go-data-crawl2-01 的 pdf_page_router.go，包名为 task，类型 PdfPageRouter，测试经 gsb/batch53-go-data-crawl2-01 导入。

关键方法签名保持如下：

NewPdfPageRouter(cfg RouterConfig) *PdfPageRouter
OpenDocument(doc Document) (DocID, error)
ClassifyPage(doc DocID, page int) (PageKind, error)
ExtractText(doc DocID, page int) (TextBlock, error)
QueueImage(doc DocID, page int) (JobID, error)
CompleteImage(job JobID, result TextBlock) error
Assemble(doc DocID) (DocumentText, error)
SetBudget(doc DocID, pages int) error
Retry(job JobID) error
Stats(doc DocID) (DocStats, error)
Snapshot() ([]byte, error)
Restore([]byte) error

需要修好的行为：

1. 文档标识为空、页数为零、页码不从 1 连续编排或同一页码重复出现时拒绝打开并返回 ErrInvalidDocument；页数超过单文档上限返回 ErrTooManyPages；同一标识重复打开返回 ErrDocExists，已打开的文档不受影响。
2. 同一份文档里，有完整文字层的页直接抽出文字，文字层缺失或不完整的页单独进入图像队列，两者各走一条路径；不允许因为部分页缺字就把整份文档改走图像识别。ClassifyPage 对这两类页分别返回 PageKindText 与 PageKindImage，页码越界返回 ErrPageOutOfRange，文档不存在返回 ErrDocNotFound。
3. 对图像页调用 ExtractText 返回 ErrPageNotText，不得返回空文本冒充成功；文字层页的结果要带页码、原文与文字层来源。
4. QueueImage 对同一图像页重复入队返回同一个任务标识且队列长度不变；对文字层页调用返回 ErrPageNotImage；队列长度达到上限返回 ErrQueueFull。
5. CompleteImage 只接受已存在的任务，未知任务返回 ErrJobNotFound，已完成任务再次提交返回 ErrJobDone；识别结果文本为空按失败处理并返回 ErrEmptyResult，该页保留失败状态。
6. Assemble 严格按文档页码升序装配，与各页完成先后无关；仍有未完成页时返回 ErrPagesPending，不输出半份结果。
7. 图像页识别受页数预算约束，预算是单文档允许进入图像识别的页数总量，初始取配置上限；预算用尽后新的入队返回 ErrBudgetExhausted，已入队任务继续有效。SetBudget 拒绝负值并返回 ErrInvalidBudget，超过配置上限时按上限收敛而不报错；下调预算不裁剪已入队任务，只拒绝后续入队。
8. 装配时缺页或识别失败的页保留占位并标记缺失，不拿上一页或下一页的内容顶替，也不因为单页失败把整份文档判为失败。
9. Retry 只对失败任务生效，非失败任务返回 ErrJobNotFailed；每次重试累计次数，超过重试上限返回 ErrRetryExhausted，任务保持失败状态，装配时仍按缺失标记而不是静默丢弃。
10. Stats 汇总总页数、文字层页数、图像页数、排队数、完成数、失败数、重试次数与当前预算，数值随操作变化。
11. 快照保存页分类、任务、已完成结果与预算；恢复后已完成的页仍可装订，未完成的页继续处于排队状态而不是被标记完成；载荷损坏返回 ErrBadSnapshot，原状态不被破坏。
12. 同一文档内的分类、入队、完成与装配必须串行，同一页并发入队只能产生一个任务；单文档页数与队列长度都是硬上限，不能靠追加绕过。

验收：在包目录执行 go test ./...，十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发入队与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
