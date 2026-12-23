import { StrictMode } from 'react';
import { createRoot } from 'react-dom/client';
import { NextUIProvider } from '@nextui-org/react';
import './index.css';
import App from './App.tsx';
import { initializeLocale } from './i18n';
import { toast } from './components/Toast';

async function start() {
  try {
    await initializeLocale();
  } catch {
    // Keep the source language usable if the English chunk is unavailable.
    toast.error('Could not load English. Please try again in Settings.');
  }

  createRoot(document.getElementById('root')!).render(
    <StrictMode>
      <NextUIProvider>
        <App />
      </NextUIProvider>
    </StrictMode>,
  );
}

void start();
