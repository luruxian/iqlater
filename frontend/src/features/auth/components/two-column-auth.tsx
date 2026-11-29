import type React from 'react';
import { useTranslation } from 'react-i18next';
import { appPath } from '@/lib/app-path';
import RoutingPreview from './routing-preview';

export interface TwoColumnAuthProps {
  title: React.ReactNode;
  description?: React.ReactNode;

  children: React.ReactNode;
  rightFooter?: React.ReactNode;
  rightMaxWidthClassName?: string; // e.g. 'max-w-md'
}

/**
 * TwoColumnAuth
 * Shared left/right layout for Sign-In, Sign-Up and Initialization.
 * Left panel: IQLater brand message and routing example (desktop only).
 * Right panel: white form surface, left-aligned, no card shell.
 */
export default function TwoColumnAuth({
  title,
  description,
  children,
  rightFooter,
  rightMaxWidthClassName = 'max-w-md',
}: TwoColumnAuthProps) {
  const { t } = useTranslation();
  return (
    <div className='flex min-h-screen'>
      <section className='auth-dot-field relative hidden flex-col justify-between overflow-hidden px-14 pt-32 pb-12 lg:flex lg:w-[56%]'>
        <div className='relative max-w-[520px]'>
          <h2 className='text-[clamp(44px,4.6vw,64px)] leading-[1.03] font-bold tracking-[-0.06em] text-balance [word-break:keep-all]'>{t('auth.brand.title')}</h2>
          <p className='mt-6 max-w-[440px] text-base leading-[1.8] text-[#667067]'>{t('auth.brand.description')}</p>
          <div className='mt-12 max-w-[480px]'>
            <RoutingPreview />
          </div>
        </div>
        <p className='relative text-xs text-[#667067]'>© {new Date().getFullYear()} IQLater.</p>
      </section>

      <section
        className='relative flex min-h-screen w-full items-center bg-white px-6 pt-28 pb-12 sm:px-10 lg:w-[44%] lg:border-l lg:border-[#dedfd7] lg:px-16'
        style={
          {
            // Keep shadcn variable-based components dark-on-light regardless of the app theme.
            '--foreground': '#242b27',
            '--muted-foreground': '#667067',
            '--ring': '#bf4826',
          } as React.CSSProperties
        }
      >
        <div id='auth-card-wrapper' data-testid='auth-card-wrapper' className={`w-full ${rightMaxWidthClassName}`}>
          <img src={appPath('/iqlater-logo.png')} alt='IQLater' className='mb-8 h-16 w-auto' />
          <h1 className='text-[30px] leading-tight font-bold tracking-[-0.045em]'>{title}</h1>
          {description ? <p className='mt-2 text-[15px] leading-relaxed text-[#667067]'>{description}</p> : null}
          <div className='mt-9'>{children}</div>
          {rightFooter ? <div className='mt-10 border-t border-[#dedfd7] pt-5'>{rightFooter}</div> : null}
        </div>
      </section>
    </div>
  );
}
