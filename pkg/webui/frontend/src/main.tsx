import React from 'react';
import ReactDOM from 'react-dom/client';
import App from './App.tsx';
import './styles/index.css';
import apiService from './services/api';
import { initializeTheme } from './theme';

const cleanupTheme = initializeTheme(() => apiService.getWebThemes());
import.meta.hot?.dispose(cleanupTheme);

const rootElement = document.getElementById('root');

if (!rootElement) {
  throw new Error('Root element not found');
}

ReactDOM.createRoot(rootElement).render(
  <React.StrictMode>
    <App />
  </React.StrictMode>
);
