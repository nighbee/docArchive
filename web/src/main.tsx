// src/main.tsx
import React from 'react';
import ReactDOM from 'react-dom/client';
import { AppProviders } from './app/providers';
import { AppRouter } from './app/router';
import './components/ui/tokens.css';
import './i18n';

const root = document.getElementById('root');
if (!root) throw new Error('#root missing');
ReactDOM.createRoot(root).render(
  <React.StrictMode>
    <AppProviders>
      <AppRouter />
    </AppProviders>
  </React.StrictMode>,
);
