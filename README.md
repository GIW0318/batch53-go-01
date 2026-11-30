# batch53-go-infra-cloud2-02 / crd_conversion_router

模块路径：`gsb/batch53-go-infra-cloud2-02`
包名：`task`
实现文件：`crd_conversion_router.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-infra-cloud2-02` 导入实现）

## 题面

多版本自定义资源上线一个月后，运维通过新版本改了一个字段，切回旧版本却还是旧值；有的对象在两个版本之间来回读写几次，注解和控制器写入的未知字段就没了；更严重的是两个控制器几乎同时更新同一个对象，后提交的一方把对方刚写的新代际整份覆盖，回滚时找不到中间状态。问题落在模块 gsb/batch53-go-infra-cloud2-02 的 crd_conversion_router.go，包名为 task，类型 CRDConversionRouter，测试经 gsb/batch53-go-infra-cloud2-02 导入。

关键方法签名保持如下：

NewCRDConversionRouter(cfg RouterConfig) *CRDConversionRouter
RegisterVersion(spec VersionSpec) error
RegisterConversion(c Conversion) error
SetStorageVersion(version string) error
SetServed(version string, served bool) error
Convert(obj map[string]any, from, to string) (map[string]any, error)
Read(id, version string) (ObjectView, error)
Write(id, version string, body map[string]any, expectedGeneration int64) (int64, error)
Validate(version string, body map[string]any) error
Versions() []VersionInfo
Object(id string) (ObjectView, bool)
DeleteObject(id string) error
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 版本名为空白、重复或超过版本数上限分别返回 ErrInvalidVersion、ErrVersionExists、ErrVersionLimit；注册成功后 Versions 按名称升序列出，存储版本标记唯一。
2. SetStorageVersion 只接受已注册版本，未知版本返回 ErrVersionUnknown，空白返回 ErrInvalidVersion；存储版本固定后，新写入一律以该版本落盘。
3. 转换边由 From、To、Renames 与 Drop 描述，两端必须是已注册版本且不能相同，非法边返回 ErrInvalidConversion，重复边返回 ErrConversionExists。
4. Convert 沿版本图选最短有向路径，路径等长时按版本名升序稳定选择；版本未知返回 ErrVersionUnknown，无路径返回 ErrNoConversionPath，入参 map 不得被就地修改。
5. 转换只改 Renames 与 Drop 声明的字段，其余字段含未知字段与注解必须原样带过；重命名源字段缺失时不得凭空造值，目标字段已有值时以转换结果为准。
6. 版本默认值只在读取结果里补齐缺失字段，已有值一律保留；默认值不得写回存储，也不得覆盖转换器带出的字段。
7. Write 先把请求版本的对象转到存储版本，校验或转换失败时整次写入不落盘；成功返回新代际，代际从 1 开始单调递增。
8. 写入已停用的服务版本返回 ErrVersionNotServed；停用只影响读写入口，不改变已登记版本、转换边与已存对象。
9. Write 的代际与当前代际不符返回 ErrGenerationConflict，不得用转换后的内容覆盖新代际；对象不存在时只接受 0。
10. Validate 按版本必填字段与单对象字段数上限检查，缺字段返回 ErrValidation，超上限返回 ErrFieldLimit，未知版本返回 ErrVersionUnknown。
11. 快照保存版本、服务标记、默认值、转换边、存储版本与对象代际；恢复后读写与转换结果一致，载荷损坏返回 ErrBadSnapshot 且不破坏现有数据。

硬性约束：转换失败不得留下半写对象，对象写入按代际比较提交，并发读只能看到完整旧对象或完整新对象；快照必须原子读取，恢复要么全成要么全不成；版本数与单对象字段数是硬上限。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发写入与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
