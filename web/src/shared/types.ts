// GoFin DTO shapes — the Jellyfin-style DTOs this face reads,
// typed. Mirrors what the TV app
// consumes from the same server.

export interface ImageTags {
  Primary?: string;
  Thumb?: string;
  [kind: string]: string | undefined;
}

export interface UserDataDto {
  PlaybackPositionTicks?: number;
  Played?: boolean;
  PlayedPercentage?: number;
  Likes?: boolean | null;
}

export interface MediaStreamDto {
  Type: string; // Video | Audio | Subtitle
  Index: number;
  Codec?: string;
  Language?: string;
  DisplayTitle?: string;
  Title?: string;
  IsDefault?: boolean;
  Channels?: number;
  Width?: number;
  Height?: number;
  ColorTransfer?: string;
}

export interface MediaSourceDto {
  Id?: string;
  Container?: string;
  MediaStreams?: MediaStreamDto[];
  SupportsDirectPlay?: boolean;
}

export interface PersonDto {
  Name: string;
  Role?: string;
  Type?: string;
  ImageUrl?: string;
}

export interface TechInfoDto {
  AudioFamily?: string;
  AudioTier?: string;
  VideoCodec?: string;
  Resolution?: string;
  Channels?: string;
}

export interface ChapterDto {
  StartPositionTicks?: number;
}

export interface ItemDto {
  Id: string;
  Name: string;
  Type: string; // Movie | Series | Season | Episode | CollectionFolder …
  CollectionType?: string; // movies | tvshows (on library views)
  ParentId?: string;
  Container?: string;
  SeriesName?: string;
  SeriesId?: string;
  SeasonId?: string;
  IndexNumber?: number;
  ParentIndexNumber?: number;
  ChildCount?: number;
  ImageTags?: ImageTags;
  BackdropImageTags?: string[];
  Overview?: string;
  ProductionYear?: number;
  RunTimeTicks?: number;
  CommunityRating?: number;
  Genres?: string[];
  UserData?: UserDataDto;
  DateCreated?: string;
  MediaSources?: MediaSourceDto[];
  People?: PersonDto[];
  TechInfo?: TechInfoDto | null;
  Chapters?: ChapterDto[];
  CreditsStartTicks?: number;
}

export interface ItemsResponse {
  Items: ItemDto[];
  TotalRecordCount?: number;
}

export interface AuthResponse {
  AccessToken: string;
  User: { Id: string; Name: string };
}

export interface PlaybackInfoResponse {
  PlaySessionId?: string;
  MediaSources?: MediaSourceDto[];
}

/* a library as the Views call returns it — the face treats
   library DTOs as their own small shape */
export interface LibraryDto {
  Id: string;
  Name: string;
  CollectionType?: string;
}

export interface ServerConfigDto {
  ServerName?: string;
  UserName?: string;
  UserPasswordHash?: string;
  Theme?: string;
  Accent?: string;
  TranscodingEnabled?: boolean;
  FFmpegPath?: string;
  HardwareAcceleration?: string;
  VaapiDevice?: string;
  TMDBAPIKey?: string;
  Libraries?: Array<{ Name: string; Type: string; Path: string }>;
  [key: string]: unknown;
}

export type ItemKind = "movie" | "series" | "season" | "episode" | "library";

/* ViewItem is the face's own shape — the item
   ({t, y, sub, specs, plot}) filled from a DTO, with real
   art URLs. Field names keep the TV app's own. */
export interface ViewItem {
  kind: ItemKind;
  id: string;
  dto: ItemDto;
  lib?: LibraryDto | null;
  series?: ViewItem;
  season?: ViewItem;
  t: string;
  y: string | number;
  sub: string;
  plot: string;
  specs: string[];
  tech: TechInfoDto | null;
  poster: string;
  fanart: string;
  still?: string; // episodes: the chapter capture
  badge?: string; // episodes: "S01E02"
  p1: string; // placeholder palette
  p2: string;
}

/* a Continue Watching entry: either kind — a
   part-watched resume or a series' computed next episode */
export interface UnfEntry {
  kind: string;
  id: string;
  dto: ItemDto;
  t: string;
  sub: string;
  y: string | number;
  poster: string;
  fanart: string;
  p1: string;
  p2: string;
  minsIn: number;
  codec: string;
  resumeTicks: number;
  playItem: ViewItem;
}

export interface CastPerson {
  n: string;
  r: string;
  img: string;
  p1: string;
  p2: string;
}

export interface SeriesInfo {
  dto: ItemDto | null;
  seasons: ItemDto[];
}
