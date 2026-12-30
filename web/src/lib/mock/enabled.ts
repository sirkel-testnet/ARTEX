// Mock switch. Public variable injected at build time (only NEXT_PUBLIC_ prefix is readable in the browser).
// Set NEXT_PUBLIC_MOCK=1 on Vercel to make the whole site use mock, no backend needed.
export const MOCK = process.env.NEXT_PUBLIC_MOCK === "1";
