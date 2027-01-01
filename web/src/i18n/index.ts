import { useSyncExternalStore } from 'react';

export type Locale = 'zh-CN' | 'en';

export const localeOptions: { key: Locale; label: string }[] = [
  { key: 'zh-CN', label: '简体中文' },
  { key: 'en', label: 'English' },
];

const STORAGE_KEY = 'sbm-locale';
const listeners = new Set<() => void>();

function readSaved(): Locale | null {
  try {
    const saved = localStorage.getItem(STORAGE_KEY);
    if (saved === 'zh-CN' || saved === 'en') return saved;
  } catch {
    // localStorage can be unavailable (privacy mode); fall back to detection.
  }
  return null;
}

// A manual choice wins. Otherwise only English browsers start in English;
// every other or unknown language starts in Chinese, the source language.
function detect(): Locale {
  const saved = readSaved();
  if (saved) return saved;
  const language = typeof navigator === 'undefined' ? '' : navigator.language || '';
  return /^en(-|$)/i.test(language) ? 'en' : 'zh-CN';
}

let current: Locale = 'zh-CN';
let requested: Locale = current;
let english: typeof import('./en.ts') | undefined;

function applyDocumentLocale(locale: Locale) {
  if (typeof document !== 'undefined') {
    document.documentElement.lang = locale;
  }
}

export function initializeLocale() {
  return changeLocale(detect(), false);
}

export function getLocale(): Locale {
  return current;
}

export function setLocale(locale: Locale) {
  return changeLocale(locale, true);
}

async function changeLocale(locale: Locale, persist: boolean) {
  requested = locale;
  if (locale === 'en' && !english) {
    english = await import('./en.ts');
    // A newer selection takes precedence while the chunk is loading.
    if (requested !== locale) return;
  }
  applyDocumentLocale(locale);
  if (current === locale) return;
  current = locale;
  if (persist) {
    try {
      localStorage.setItem(STORAGE_KEY, locale);
    } catch {
      // Ignore storage failures; the choice still applies for this session.
    }
  }
  listeners.forEach((listener) => listener());
}

export function subscribeLocale(listener: () => void): () => void {
  listeners.add(listener);
  return () => listeners.delete(listener);
}

export function useLocale(): Locale {
  return useSyncExternalStore(subscribeLocale, getLocale);
}

/**
 * Translate a message. `message` is the Chinese source text; the English
 * dictionary maps it to English. Unknown messages fall back to the source.
 * Placeholders use `{name}` and are filled from `params`.
 */
export function t(message: string, params?: Record<string, string | number | boolean | null | undefined>): string {
  let text = current === 'en' && english && Object.hasOwn(english.en, message) ? english.en[message] : message;
  if (params) {
    for (const [key, value] of Object.entries(params)) {
      text = text.split(`{${key}}`).join(value === null || value === undefined ? '' : String(value));
    }
  }
  return text;
}

let compiledTemplates: Array<{ re: RegExp; replacement: string }> | null = null;

function getCompiledTemplates(backendTemplates: Array<[string, string]>) {
  if (compiledTemplates) return compiledTemplates;
  compiledTemplates = backendTemplates.map(([template, replacement]) => {
    const parts = template.split(/%[svdwq]/);
    const pattern = parts.map((part) => part.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')).join('([\\s\\S]*)');
    return { re: new RegExp(`^${pattern}$`), replacement };
  });
  return compiledTemplates;
}

function translateBackendMessage(message: string, depth: number): string {
  if (!english) return message;
  if (Object.hasOwn(english.en, message)) return english.en[message];
  if (depth >= 4) return message;
  for (const { re, replacement } of getCompiledTemplates(english.backendTemplates)) {
    const match = message.match(re);
    if (match) {
      return replacement.replace(/\{(\d+)\}/g, (_, index) =>
        translateBackendMessage(match[Number(index) + 1] ?? '', depth + 1));
    }
  }
  return message;
}

/**
 * Translate a message composed by the backend. Exact matches use the main
 * dictionary; runtime-composed messages (`"prefix: " + err` or fmt.Sprintf)
 * are matched against the backend templates, nested captured messages are
 * translated recursively, and unknown messages pass through unchanged.
 * Chinese never needs this — it returns as-is.
 */
export function translateBackend(message: string | undefined | null): string {
  if (!message) return '';
  if (current === 'zh-CN' || !english) return message;
  return translateBackendMessage(message, 0);
}
