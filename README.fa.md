<div dir="rtl">

# DeepGo

[English](README.md)

**ایجنت کدنویسی در یک فایل، بدون Node.js**

<img src="brand/team.png" width="800" alt="رابط DeepGo">

DeepGo یک فورک از DeepSeek Harness است: رابط وب همان است و بک‌اند با Go نوشته شده (بخش زیادی از کد با کمک Claude).

## چرا DeepGo

| | DeepGo | DeepSeek Harness 0.4.0-alpha.1 |
|---|---:|---:|
| زمان تا اولین پاسخ صفحه | حدود ۱۵ میلی‌ثانیه | حدود ۱۵۷۰ میلی‌ثانیه |
| رم سرور در حالت بیکار | حدود ۵۳ مگابایت | حدود ۲۱۵ مگابایت |
| حجم نصب | حدود ۲۲ مگابایت | حدود ۷۵۰ مگابایت به‌علاوهٔ Node.js |

اندازه‌گیری روی Linux x86_64 انجام شده و فقط سرعت اجرا و سبکی را مقایسه می‌کند، نه کیفیت مدل را. جزئیات در [README انگلیسی](README.md#benchmarks).

## امکانات

- MCP، ‏skills، ‏subagent و Agent Teams
- پنل ترمینال و تسک‌های زمان‌بندی‌شده
- ساخت فایل‌های Word، Excel و PowerPoint
- اتصال به APIهای سازگار با OpenAI یا Anthropic

## نصب

فایل مناسب سیستم خود را از [Releases](https://github.com/Default-26/Deepgo-harness/releases) دانلود و اجرا کنید. راهنمای کامل در [README انگلیسی](README.md#install-and-build) است.

## وضعیت پروژه

پروژه تازه است و همهٔ امکانات نسخهٔ اصلی را ندارد (مثلاً پلاگین‌های Cordis). اگر امتحانش کردید، باگ‌ها را در Issues گزارش کنید.

DeepGo وابسته به DeepSeek یا پروژهٔ Go نیست و تأییدی هم از آن‌ها ندارد. مجوز: [MIT](LICENSE).

</div>
