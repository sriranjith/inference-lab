import {useCallback, useEffect, useRef, useState} from 'react';
import {api} from '../api/client';

export const refreshInterval = 5000;

export function useCatalog() {
  const [items, setItems] = useState(null);
  const [error, setError] = useState('');
  const latest = useRef(null);

  const refresh = useCallback(async () => {
    latest.current?.abort();
    const request = new AbortController();
    latest.current = request;
    try {
      const models = await api.catalog(request.signal);
      if (!request.signal.aborted) {
        setItems(models);
        setError('');
      }
    } catch (error) {
      if (!request.signal.aborted) setError(error.message);
    } finally {
      if (latest.current === request) latest.current = null;
    }
  }, []);

  useEffect(() => {
    refresh();
    const timer = setInterval(() => {
      // Poll serially so a slow response can still complete.
      if (!latest.current) refresh();
    }, refreshInterval);
    return () => {
      clearInterval(timer);
      latest.current?.abort();
    };
  }, [refresh]);

  return {items, error, refresh};
}
