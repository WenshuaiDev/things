# web

`things` 项目的前端，使用 React、TypeScript 与 Vite。静态检查使用 oxlint，组件测试使用 Vitest、Testing Library 与 jsdom。

常用命令：

```bash
npm run dev
npm run build
npm run lint
npm test
npm run test:watch
```

也可以在仓库根目录运行：

```bash
./dev web dev
./dev web build
./dev test web
```

本地开发配置由仓库根目录的 `./dev config` 生成到 `.env.local`。
