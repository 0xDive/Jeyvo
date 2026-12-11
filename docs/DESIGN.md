---
name: Jeyvo
description: Локальная медиатека с поиском по архиву и просмотром эфиров с чатом.
colors:
  accent: "#ffc45c"
  accent-hover: "#ffd383"
  primary-ink: "#22201b"
  bg: "#101114"
  sidebar: "#16171b"
  panel: "#191b20"
  panel2: "#21232a"
  button-bg: "#23252b"
  hover: "#292c33"
  line: "#303239"
  text: "#f5f6f8"
  muted: "#b8bdc8"
  dim: "#969eac"
  danger: "#ed827c"
  warn: "#dcb174"
  good: "#82c7a4"
typography:
  body:
    fontFamily: "Segoe UI Variable, Segoe UI, system-ui, sans-serif"
    fontSize: "14px"
    fontWeight: 400
    lineHeight: 1.5
  archive:
    fontFamily: "Segoe UI Variable, Segoe UI, system-ui, sans-serif"
    fontSize: "30px"
    fontWeight: 600
    lineHeight: 1.25
    letterSpacing: "-0.025em"
  title:
    fontFamily: "Segoe UI Variable, Segoe UI, system-ui, sans-serif"
    fontSize: "15px"
    fontWeight: 600
    lineHeight: "22px"
rounded:
  label: "5px"
  nav: "8px"
  control: "9px"
  poster: "12px"
  dialog: "16px"
spacing:
  xs: "4px"
  sm: "8px"
  md: "12px"
  lg: "16px"
  xl: "24px"
components:
  button-primary:
    backgroundColor: "{colors.accent}"
    textColor: "{colors.primary-ink}"
    rounded: "{rounded.control}"
    padding: "0 14px"
  button-secondary:
    backgroundColor: "{colors.button-bg}"
    textColor: "{colors.text}"
    rounded: "{rounded.control}"
    padding: "0 14px"
  button-danger:
    backgroundColor: "{colors.danger}"
    textColor: "{colors.primary-ink}"
    rounded: "{rounded.control}"
    padding: "0 14px"
  search:
    backgroundColor: "{colors.panel}"
    textColor: "{colors.text}"
    rounded: "{rounded.control}"
    padding: "0 12px"
  nav-active:
    textColor: "{colors.accent}"
    rounded: "{rounded.nav}"
    padding: "0 12px"
  favorite:
    textColor: "{colors.muted}"
    rounded: "{rounded.control}"
    padding: "0 14px"
  poster:
    backgroundColor: "{colors.panel2}"
    rounded: "{rounded.poster}"
---
# Jeyvo

## Overview

**Локальная видеотека**

В архиве внимание привлекают кадры и названия эфиров. На странице просмотра главное место занимает видео, рядом можно читать чат.

- Общая навигация для архива и служебных разделов.
- Поиск по названию или каналу в обоих видах архива.
- Янтарная отметка сохранённой позиции.

[Архив на компьютере](archive.jpg) · [Архив на телефоне](archive-mobile.jpg)

Снимки сделаны с тестовыми записями и кадрами, сгенерированными в FFmpeg.

## Colors

В таблице токенов указана тёмная тема. Используйте одноимённые CSS-переменные из [design_unslop.css](../internal/webui/static/design_unslop.css). В светлой теме акцент темнеет до `#875309`, системная тема следует настройке устройства.

Янтарный выделяет основную кнопку, выбор и фокус. Для ошибок используйте `--danger`, для предупреждений `--warn`, для готовности `--good`. Состояние поясняйте текстом.

## Typography

Системные шрифты работают без загрузки из сети. Под кадром оставьте до двух строк для названия. Канал и дату наберите мельче (12 px). Для длительности и счётчиков используйте табличные цифры.

## Layout

- [Навигация](../internal/webui/static/navigation_ui.css) занимает боковую панель. При ширине окна до 900 px появляется верхняя панель. На телефоне высота пункта меню увеличивается до 44 px.
- [Архив](../internal/webui/static/library_compact.css) подбирает число колонок по доступному месту. Минимальная ширина карточки составляет 250 px или всю ширину узкого контейнера. Между колонками оставьте 20 px. При ширине **контейнера** до 780 px вкладки переходят на отдельную строку, до 560 px поиск занимает всю строку.
- [Плеер](../internal/webui/static/player_ui.css) отводит чату правую колонку. При ширине **окна** до 800 px чат переходит под видео.

## Elevation & Depth

Кадры размещайте прямо на фоне страницы. Тонкая граница отделяет поля и панели. Диалог восстановления отбрасывает тень на затемнённый фон.

## Shapes

У превью пропорции 16∶9. Скругление кадра обрезает изображение и полосу прогресса по общему контуру. Для длительности используйте небольшую тёмную подложку в правом нижнем углу.

## Components

- **Поиск.** При фокусе подсветите рамку и значок. Скройте подсказку клавиши `/`.
- **Выбор.** Активный раздел бокового меню выделите фоном и полужирным текстом. Под выбранной вкладкой архива проведите линию толщиной 2 px.
- **Запись.** При наведении и клавиатурном фокусе покажите действие поверх кадра. Если превью отсутствует, сохраните место под него и покажите подпись.
- **Движение.** При включённом ограничении анимации отключайте увеличение кадра и переходы кнопок.

## Do's and Don'ts

### Do

- Сохраняйте видимый фокус при переходе с клавиатуры.
- Различайте пустой архив и поиск без результатов.

### Don't

- Не показывайте полосу прогресса без сохранённой позиции.
- Не загружайте шрифты и значки из внешних сервисов.
