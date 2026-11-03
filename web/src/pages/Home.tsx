// src/pages/Home.tsx — role-aware redirect (plan §4 line 55)
import { Navigate } from 'react-router-dom';
import { useAuth } from '../auth/context';
import { roleHome } from '../app/router';

export default function Home() {
  const { user } = useAuth();
  return <Navigate to={roleHome(user?.role)} replace />;
}
