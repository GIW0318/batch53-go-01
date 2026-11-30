# batch53-go-safety-vuln-04 / dicom_dataset_auditor

模块路径：`gsb/batch53-go-safety-vuln-04`
包名：`task`
实现文件：`dicom_dataset_auditor.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-safety-vuln-04` 导入实现）

## 题面

医院影像平台在一次合规复查中被指出：两千份检查的私有标签没有列全，原因是审计只扫了最外层数据元素，嵌套序列里的厂商字段全部漏掉；另一批数据的像素信息被重新导出后花屏，复盘发现审计工具把封装格式的像素当成原始像素统计了长度；还有一份畸形数据集让解析进程直接崩溃，值班同学只拿到一个空结论。问题集中在模块 gsb/batch53-go-safety-vuln-04 的 dicom_dataset_auditor.go，包名 task，类型 DicomDatasetAuditor，测试经 gsb/batch53-go-safety-vuln-04 导入。该类型需要补齐数据集登记、文件元信息解析、元素遍历、序列展开、私有标签检查、像素数据定位与审计结论。

关键方法签名保持如下：

NewDicomDatasetAuditor(cfg DicomConfig) *DicomDatasetAuditor
RegisterDataset(datasetID string, meta FileMeta, elements []Element) error
ParseFileMeta(datasetID string) (FileMeta, error)
WalkElements(datasetID string) ([]ElementRef, error)
ExpandSequence(datasetID string, path string) ([]ElementRef, error)
ElementAt(datasetID string, path string) (ElementRef, bool)
PrivateTags(datasetID string) []ElementRef
LocatePixelData(datasetID string) (PixelInfo, error)
AuditVerdict(datasetID string) (DicomVerdict, error)
ExportSnapshot() ([]byte, error)
RestoreSnapshot(data []byte) error

需要修好的行为：

1. 数据集标识为空白时登记拒绝并返回 ErrInvalidDataset。
2. 传输语法必须显式给出，缺失返回 ErrMissingTransferSyntax；只接受 explicit_le、implicit_le、explicit_be，其它取值返回 ErrUnsupportedSyntax，不得回落到默认语法猜测。
3. 元素标签必须是逗号分隔的两段四位十六进制，格式不符返回 ErrInvalidTag。
4. 递归统计的元素总数超过配置上限返回 ErrElementLimit，整份登记失败。
5. 序列嵌套深度从最外层算一层，超过配置上限返回 ErrSequenceDepth。
6. 声明未定义长度的元素必须带结束标记，缺失时返回 ErrUndefinedLength；长度小于负一的元素返回 ErrMalformedLength，不得越界读取。
7. 遍历按先根后子的文档顺序输出，引用要写出标签、斜杠分隔的路径、层级与长度。
8. 展开序列只返回直接子元素；目标不是序列返回 ErrNotSequence，路径不存在返回 ErrElementNotFound。
9. 按路径取元素要能定位嵌套层级；同一标签出现在序列内外时按层级分别记录，路径与层级都要保留，不能合并成一条。
10. 私有标签按组号为奇数识别并逐条列出；存在私有标签时结论状态为 flagged，没有时为 clean。
11. 像素数据按固定标签定位并报告长度与是否封装；原始像素长度超过像素预算返回 ErrPixelBudget；封装格式的像素不能再按原始像素解析。
12. 快照超过配置上限返回 ErrSnapshotTooLarge；恢复整体替换现有状态，载荷损坏返回 ErrBadSnapshot 且不动现有数据。

硬约束：登记、遍历与结论生成会被多个影像采集协程并发调用，同一次遍历只能看到一份完整元素树；快照恢复要么全部生效要么完全不生效，进程重启后元素树、私有标签与像素信息必须原样恢复；元素数、序列深度、单元素长度、像素预算与快照大小五项都是硬上限，不允许先读入再裁剪。

验收：在包目录执行 go test ./...，现有十五条用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发采集与重启恢复请自行构造场景核验；只做本地实现。

## 运行方式

```bash
go test ./...
```
