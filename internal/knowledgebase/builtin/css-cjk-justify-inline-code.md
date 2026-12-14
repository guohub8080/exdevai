---
id: css-cjk-justify-inline-code
title: "中文段落 text-align: justify 遇行内 inline-block 代码撑散汉字"
tags: [css, cjk, typography, mdx]
created: 2026-12-11
---

现象：中文段落开启 `text-align: justify` 后，行内一旦出现较长无空格 token（URL、API 名、`display: inline-block` 的行内 `<code>`），整块代码掉到下一行，上一行汉字被拉出巨大空隙（或设 `inter-word` 后仅有的单个空格被拉成裂河）。

根因：`display: inline-block` 让行内代码成为不可折行的超大盒，耗尽行内断点资源；仅改 `text-justify: inter-word` 会在中文稀缺空格处把拉伸全部灌进唯一空格。

避坑做法（容器 + 行内元素组合解）：
- 行内 `<code>`、徽章等一律用 `display: inline` + `overflow-wrap: anywhere` 随文字流折行，不用 `inline-block`。
- 段落/列表容器配 `word-break: break-all` 补足断点资源，配合 `text-justify: inter-character` 将剩余空白均匀摊入字符间隙，既无大空隙也无空格裂河。
