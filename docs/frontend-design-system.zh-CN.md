# Media2API 前端设计系统

设计系统服务于重复使用的管理控制台。共享视觉令牌和组件应保持一致，Feature 页面只
负责自己的信息层级、操作和响应式布局。

## 样式所有权

- `frontend/src/styles/tokens.css`：颜色、字体、间距、控件高度、圆角和动效等语义令牌。
- `frontend/src/styles/console.css`：基础排版、reset 和共享控件的通用外观。
- `frontend/src/styles/visual-system.css`：应用壳层、导航和主工作区布局。
- `frontend/src/shared/components/`：共享组件的结构、交互和组件级样式。
- `frontend/src/features/`：具体页面的业务布局和响应式规则。

新增跨页面样式先检查并扩展现有令牌和共享组件。Feature 样式不复制共享控件的基础
状态，也不建立另一套全局颜色、字体、圆角或阴影定义。

## 控件与交互

表单、弹窗、抽屉、目录、表格和反馈状态优先组合 `shared/components/` 中已有组件。
模态交互需保持键盘焦点、关闭确认、忙碌状态和滚动行为一致。状态不能只靠颜色表达；
错误、加载和空数据应有清晰且可访问的文本语义。

控件、图表和列表应为固定或受约束的内容设置稳定尺寸，避免数据变化引起页面跳动。
桌面和窄屏都要检查文字换行、页面溢出、弹层定位和主要操作可达性。

前端源码组织见[前端架构](frontend-architecture.zh-CN.md)，开发及验证命令见
[前端开发指南](../frontend/README.md)。
