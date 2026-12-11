export type ImagePlatform = {
    os: string;
    architecture: string;
    variant: string;
};

export function getImagePlatformLabel({ os, architecture, variant }: ImagePlatform): string {
    return variant ? `${os}/${architecture}/${variant}` : `${os}/${architecture}`;
}
