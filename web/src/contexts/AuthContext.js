import React, { createContext, useCallback, useContext, useEffect, useMemo, useState } from 'react';
import { logoutUser, restoreUserSession } from '../services/auth';
import { onSessionExpired, setAccessToken } from '../services/api';
import { startCacheSession, endCacheSession, cacheSession, onCacheReset } from '../cache/session';
import { broadcastLogout } from '../cache/repository';
import { confirmMutations } from '../services/mutations';

const AuthContext = createContext(null);

export const AuthProvider = ({ children }) => {
  const [user, setUser] = useState(null);
  const [ready, setReady] = useState(false);

  useEffect(() => () => endCacheSession(), []);
  useEffect(() => onCacheReset(reason => { if (reason === 'session') { setAccessToken(null); setUser(null); } }), []);
  useEffect(() => onSessionExpired(() => { endCacheSession(); setUser(null); }), []);

  useEffect(() => {
    let active = true;
    restoreUserSession()
      .then(session => { if (active) { startCacheSession(session.user.id); setUser(session.user); void confirmMutations(); } })
      .catch(() => {})
      .finally(() => { if (active) setReady(true); });
    return () => { active = false; };
  }, []);

  const login = useCallback(session => { startCacheSession(session.user.id); setUser(session.user); void confirmMutations(); }, []);
  const logout = useCallback(async () => {
    broadcastLogout(cacheSession.userId); endCacheSession(); setUser(null);
    await logoutUser().catch(() => {});
  }, []);

  const value = useMemo(() => ({ user, ready, login, logout }), [user, ready, login, logout]);
  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>;
};

export const useAuth = () => useContext(AuthContext);
