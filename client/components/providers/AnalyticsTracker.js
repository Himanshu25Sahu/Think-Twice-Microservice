'use client';

import { useEffect } from 'react';
import { usePathname } from 'next/navigation';
import { startTracking, trackPageView } from '@/utils/tracker';

// Mounted once in the root layout: starts the tracker and reports each route change.
export default function AnalyticsTracker() {
  const pathname = usePathname();

  useEffect(() => {
    startTracking();
  }, []);

  useEffect(() => {
    trackPageView(pathname);
  }, [pathname]);

  return null;
}
