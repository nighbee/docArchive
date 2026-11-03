# DocArchive AI — web (F0 scaffold + F1 batches/upload)

Operator-grade bilingual (RU/KZ) SPA. Server-first: thin client over `POST /auth/*`, cursor lists,
presigned upload, ETag `If-Match`, SSE ticket flow. No MUI/Antd — native controls first.

## How to run

```bash
cd web
npm install
npm run codegen   # regen src/api/schema.d.ts from ../api/openapi.yaml after spec changes
npm run dev       # vite :5173, proxies /api -> http://localhost:8080
```

Backend dep: Fiber API live at `localhost:8080` (`/api/v1`, JWT + refresh cookie, ETag/If-Match,
SSE ticket flow). Offline dev: MSW handlers in `src/mocks/handlers.ts` (openapi examples).

## Scripts

- `npm run dev` — vite :5173 (`/api` → `localhost:8080`)
- `npm run build` / `preview` — production bundle + local preview
- `npm run typecheck` — `tsc --noEmit`
- `npm run lint` / `test` (`vitest run`) / `test:e2e` (`playwright test`)
- `npm run codegen` — `openapi-typescript ../api/openapi.yaml -o src/api/schema.d.ts`

## Env

- `.env.development`: `VITE_API_BASE_URL=http://localhost:8080/api/v1`
- `.env.production`: `VITE_API_BASE_URL=/api/v1` (same-origin; bake at build, on-prem)
- `VITE_ENABLE_KZ_UI=true`, `VITE_DEFAULT_LOCALE=ru`

## Routes

`/login` · `/` (role redirect) · `/batches` · `/batches/new` · `/batches/:id` ·
`/review` · `/review/:taskId` · `/documents/:id` · `/cases` · `/cases/:id` ·
`/search` · `/exports` · `/dashboard` · `/admin/schemas` · `/admin/users` ·
`/admin/api-keys` · `/audit` · 404.

## Deploy

`web/Dockerfile`: node build → nginx-alpine, SPA fallback, `/api/` → `api:8080`.
Used by `deploy/compose` pilot `web` service.
