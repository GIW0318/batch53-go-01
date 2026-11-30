# batch53-go-data-crawl2-05 / text_encoding_resolver

模块路径：`gsb/batch53-go-data-crawl2-05`
包名：`task`
实现文件：`text_encoding_resolver.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-data-crawl2-05` 导入实现）

## 题面

内容站接入多语言源后，同一批抓取结果里混着 GBK 和 Shift_JIS 页面，正文里频繁出现方块和问号；有的页面明明声明了编码却被字节序标记覆盖，运营改完站点覆盖设置后又发现已经入库的旧文本跟着变了。问题落在模块 gsb/batch53-go-data-crawl2-05 的 text_encoding_resolver.go，包名为 task，类型 EncodingResolver，测试经 gsb/batch53-go-data-crawl2-05 导入。

关键方法签名保持如下：

NewEncodingResolver(cfg ResolverConfig) *EncodingResolver
SetProfile(site string, profile EncodingProfile) error
Detect(site string, header string, body []byte) (Encoding, Confidence, error)
Decode(site string, body []byte) (string, error)
Override(site string, encoding Encoding, reason string) error
Verify(site string, sample []byte) (EncodingReport, error)
SetMinConfidence(v float64) error
CacheStats() CacheStats
Invalidate(site string) error
Stats(site string) (EncodingStats, error)
NewDecoder(site string) (*Decoder, error)
(*Decoder) Write(chunk []byte) (string, error)
(*Decoder) Flush() (string, error)
Snapshot() ([]byte, error)
Restore([]byte) error

需要修好的行为：

1. SetProfile 校验：站点为空返回 ErrInvalidSite；编码不在支持集合返回 ErrInvalidEncoding；样本超过长度上限返回 ErrSampleTooLarge；画像条数超过上限返回 ErrProfileLimit。
2. 判定顺序为字节序标记、响应头声明、文档内声明、字节模式投票；字节序标记优先级最高，与响应头或文档声明冲突时只记录冲突，不改变标记判定的结果。
3. 响应头与文档内声明冲突时记录冲突并按置信度裁决；无法识别的声明不当作结论，继续向后判定并在统计中计一次冲突。
4. 支持 UTF-8、UTF-16LE、UTF-16BE、GB18030（GBK 与 GB2312 声明归入该家族）、Shift_JIS 与 ISO-8859-1；其他标签不算有效声明。
5. 无任何声明时按字节模式投票；合法多字节 UTF-8 判为 UTF-8；判定结果带置信度，低置信度时先回退站点画像，画像仍不足再按 UTF-8 并标记，不凭空猜测编码。
6. 置信度阈值只接受大于零且不超过一的值，否则返回 ErrInvalidConfidence；低于阈值的判定不算通过，但不得因此丢弃已读取的字节。
7. 多字节字符跨块边界时保留未完成字节到下一块，不能把半个字符替换成占位符；非法序列按替换字符计数并计入统计，不静默丢弃整段。
8. 解码结束仍有余下的未完成字节时，Flush 用替换字符收尾并计入非法字节数。
9. 覆盖设置只影响该站点后续的解码，不追溯改变已经返回的文本；覆盖必须带原因，原因空白返回 ErrReasonRequired，非法编码返回 ErrInvalidEncoding，未登记站点返回 ErrSiteNotFound。
10. Verify 以站点画像的编码为准逐字节校验样本：合法时 Valid 为 true；出现非法序列时 Valid 为 false 并给出非法字节数，不静默丢弃整段。校验结果放在报告里返回，只有站点不存在才返回错误。
11. 快照保存画像、覆盖与统计；恢复后同一响应的解码结果、检测结果与统计一致；载荷损坏返回 ErrBadSnapshot 且原状态不被破坏。
12. 画像与覆盖按站点串行更新；画像条数、样本长度与置信度阈值都是硬上限，不能靠追加绕过；Invalidate 清空站点记录，未知站点返回 ErrSiteNotFound；Stats 与 NewDecoder 对未登记站点返回 ErrSiteNotFound；CacheStats 给出画像、覆盖与样本计数。

验收：在包目录执行 go test ./...，十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发解码与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
