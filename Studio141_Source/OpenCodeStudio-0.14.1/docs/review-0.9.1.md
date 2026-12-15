# 0.9.1 目录选择及操作细节审查

## 对照来源
用户上传的 OpenCode v2.5.1：
- `packages/app/src/new-session/project/selector.tsx`：项目当前选中、按活动排序、添加新项目。
- `packages/desktop/src/main/files/index.ts`：`openDirectoryPicker` 使用 `openDirectory`、`createDirectory`、起始路径和取消返回 null。
- `packages/desktop/src/main/ipc-handlers/files.ts`：目录选择的独立桌面桥接入口。
- `packages/app/e2e/regression/directory-picker.spec.ts`：路径选中、取消、键盘、异常读取等测试思路。
- OpenCode GUI 官方文档 https://opencode.ai/docs/build/plugins/gui/ ：目录选择、项目草稿、桌面文件管理。

## 缺陷与处理
- 新建任务/添加项目只给绝对路径文本框：统一原生 IFileOpenDialog；允许手输路径作为回退。
- 目录不存在时展示底层 CreateFile 错误：提前统一校验、中文提示、从可访问祖先目录浏览。不会未经用户操作创建目录。
- 项目选择状态与聊天切换不同步：同步选中项目，创建后自动展开目标项目。
- 不易切换或复用工作区：最近项目与默认工作区独立入口。
- 项目登记保存失败时已创建聊天、重试可能重复：登记先于创建，保存失败与刷新失败区分。若项目成功但任务保存失败，项目仍存在，这是有意保留的行为。
- 同时点击可能造成重复原生窗口：后端单窗口锁；等待原生窗口不占 Core.mu。
- 启动任务和项目操作入口不统一：Ctrl+N/O、项目右键复制路径、侧栏及设置共享添加逻辑。

## 边界
原生选择器仅 Windows x64；Edge 预览/独立聊天窗口可能是无 owner 的原生窗口，焦点和窗口堆叠尚待实机验收。默认目录不变；未移植远程目录浏览或 Worktree。Go HTTP 测试通过不代表 Windows COM 调用实测通过。未声称当前版本完成 OpenCode 全量移植。

## Windows 验收清单
- 新建任务 → 浏览 → 选择中文含空格目录 → 创建，检查实际工作区与项目侧栏。
- 浏览 → 新建文件夹 → 选择；另一次打开后取消，验证原值保留。
- 手输不存在路径、普通文件、相对路径；确认友好提示，不创建错误任务。
- 已有项目、默认工作区、设置中添加项目；切换两个项目聊天后新建任务应选中正确目录。
- 连续点击浏览/创建，确认无重复窗口/任务；另一个任务运行时浏览，验证不阻塞后台。
- Ctrl+N/O、Esc、Enter、深浅色及高 DPI；真实 Strata 模型和所有既有功能回归。
