// src/test/env.ts — must be imported first by setup.ts so the API client picks up an absolute base URL.
import { vi } from 'vitest';

vi.stubEnv('VITE_API_BASE_URL', 'http://api.test/api/v1');
