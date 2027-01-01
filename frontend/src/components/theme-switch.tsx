import { useEffect } from 'react';
import { IconMoon, IconSun } from '@tabler/icons-react';
import { useTranslation } from 'react-i18next';
import { useTheme } from '@/context/theme-context';
import { Button } from '@/components/ui/button';

export function ThemeSwitch() {
  const { theme, setTheme } = useTheme();
  const { t } = useTranslation();

  /* Update theme-color meta tag when theme is updated */
  useEffect(() => {
    const themeColor = theme === 'dark' ? '#0a0a0a' : '#f7f7f1';
    const metaThemeColor = document.querySelector("meta[name='theme-color']");
    if (metaThemeColor) metaThemeColor.setAttribute('content', themeColor);
  }, [theme]);

  // The theme may be 'system', so flip what is on screen rather than the stored value.
  const toggleTheme = () => setTheme(document.documentElement.classList.contains('dark') ? 'light' : 'dark');

  return (
    <Button variant='ghost' size='icon' className='scale-95 rounded-full' onClick={toggleTheme}>
      <IconSun className='size-[1.2rem] scale-100 rotate-0 transition-all dark:scale-0 dark:-rotate-90' />
      <IconMoon className='absolute size-[1.2rem] scale-0 rotate-90 transition-all dark:scale-100 dark:rotate-0' />
      <span className='sr-only'>{t('theme.toggle')}</span>
    </Button>
  );
}
