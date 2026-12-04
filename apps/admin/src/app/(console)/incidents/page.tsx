import { routePage } from '@/components/records/RoutePage';

const page = routePage('incidents');

export const generateMetadata = page.generateMetadata;
export default page.Page;
