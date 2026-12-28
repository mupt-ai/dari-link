# Dari Link SDK

Let your users connect their own models and plans to your app.

```bash
npm install @mupt-ai/dari-link
```

- `@mupt-ai/dari-link/client`: open Dari Link in the browser, exchange the code, and call models. It uses only `fetch` and Web Crypto.
- `@mupt-ai/dari-link`: `createLink`, server-side helpers that store each user's connection and keep its tokens fresh.
- `@mupt-ai/dari-link/server`: Link's own endpoints and rules, for a platform built on `@mupt-ai/dari-gateway`. Apps do not need it.

Start with the [Quickstart](https://docs.dari.dev/link/quickstart).
