// src/test/server.ts — shared MSW server; base handlers come from src/mocks/handlers.ts.
import { setupServer } from 'msw/node';
import { handlers } from '../mocks/handlers';

export const server = setupServer(...handlers);
