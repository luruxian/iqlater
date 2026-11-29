import { useState } from 'react';
import { cn } from '@/lib/utils';
import { appPath } from '@/lib/app-path';

interface BrandLogoProps {
  brandLogo?: string | null;
  className?: string;
}

// Custom brand logo when configured, otherwise (or when it fails to load) the IQLater mark.
// iqlater-mark.png is the mark cropped from public/iqlater-logo.png; it is black, so dark themes invert it.
export function BrandLogo({ brandLogo, className }: BrandLogoProps) {
  const [failedSrc, setFailedSrc] = useState<string | null>(null);

  if (brandLogo && brandLogo !== failedSrc) {
    return <img src={brandLogo} alt='Brand Logo' className={cn('size-8 object-cover', className)} onError={() => setFailedSrc(brandLogo)} />;
  }

  return <img src={appPath('/iqlater-mark.png')} alt='IQLater' className={cn('size-7 object-contain dark:invert', className)} />;
}
