// ABI subset from NTgCalls v3.0.7, commit 6cbf3c5404e00f72dcefb85c6b8fb856f7078557 (LGPL-3.0).
#pragma once
#include <stdint.h>
#include <stddef.h>
#include <stdbool.h>

typedef struct ntg_instance ntg_instance;
typedef int ntg_result;
typedef enum { NTG_MEDIA_SOURCE_UNKNOWN, NTG_MEDIA_SOURCE_FILE, NTG_MEDIA_SOURCE_SHELL, NTG_MEDIA_SOURCE_FFMPEG, NTG_MEDIA_SOURCE_DEVICE, NTG_MEDIA_SOURCE_DESKTOP, NTG_MEDIA_SOURCE_EXTERNAL } ntg_media_source;
typedef enum { NTG_STREAM_MODE_CAPTURE, NTG_STREAM_MODE_PLAYBACK } ntg_stream_mode;
typedef enum { NTG_STREAM_DEVICE_MICROPHONE, NTG_STREAM_DEVICE_SPEAKER, NTG_STREAM_DEVICE_CAMERA, NTG_STREAM_DEVICE_SCREEN } ntg_stream_device;
typedef enum { NTG_CONNECTION_STATE_CONNECTING, NTG_CONNECTION_STATE_CONNECTED, NTG_CONNECTION_STATE_FAILED, NTG_CONNECTION_STATE_TIMEOUT, NTG_CONNECTION_STATE_CLOSED } ntg_connection_state;
typedef enum { NTG_CONNECTION_KIND_NORMAL, NTG_CONNECTION_KIND_PRESENTATION } ntg_connection_kind;
typedef enum { NTG_VIDEO_ROTATION_VIDEO_ROTATION_0, NTG_VIDEO_ROTATION_VIDEO_ROTATION_90, NTG_VIDEO_ROTATION_VIDEO_ROTATION_180, NTG_VIDEO_ROTATION_VIDEO_ROTATION_270 } ntg_video_rotation;
typedef struct { ntg_connection_state state; ntg_connection_kind kind; } ntg_connection_info;
typedef struct { int32_t g; uint8_t* p; size_t p_len; uint8_t* random; size_t random_len; } ntg_dh_config;
typedef struct { int64_t key_fingerprint; uint8_t* g_a_or_b; size_t g_a_or_b_len; } ntg_auth_params;
typedef struct { uint64_t id; char* ipv4; char* ipv6; uint16_t port; char* username; char* password; bool turn; bool stun; bool tcp; uint8_t* peer_tag; size_t peer_tag_len; } ntg_rtc_server;
typedef struct { ntg_media_source media_source; uint32_t sample_rate; uint8_t channel_count; char* input; bool keep_open; } ntg_audio_description;
typedef struct { ntg_media_source media_source; int16_t width; int16_t height; uint8_t fps; char* input; bool keep_open; } ntg_video_description;
typedef struct { ntg_audio_description* microphone; ntg_audio_description* speaker; ntg_video_description* camera; ntg_video_description* screen; } ntg_media_description;
typedef struct { int64_t absolute_capture_timestamp_ms; ntg_video_rotation rotation; uint16_t width; uint16_t height; } ntg_frame_data;
typedef struct { int64_t ssrc; uint8_t* data; size_t data_len; ntg_frame_data frame_data; } ntg_frame;
ntg_instance* ntg_instance_create(void);
void ntg_instance_destroy(ntg_instance*);
const char* ntg_get_version(void);
const char* ntg_last_error(void);
void ntg_bytes_free(void*);
void ntg_auth_params_free(ntg_auth_params*);
ntg_result ntg_create_p2p_call(ntg_instance*, int64_t);
ntg_result ntg_init_exchange(ntg_instance*, int64_t, ntg_dh_config, const uint8_t*, size_t, uint8_t**, size_t*);
ntg_result ntg_exchange_keys(ntg_instance*, int64_t, const uint8_t*, size_t, int64_t, ntg_auth_params*);
ntg_result ntg_connect_p2p(ntg_instance*, int64_t, const ntg_rtc_server*, size_t, const char**, size_t, bool, const char*);
ntg_result ntg_set_stream_sources(ntg_instance*, int64_t, ntg_stream_mode, ntg_media_description);
ntg_result ntg_send_signaling_data(ntg_instance*, int64_t, const uint8_t*, size_t);
ntg_result ntg_send_external_frame(ntg_instance*, int64_t, ntg_stream_device, const uint8_t*, size_t, ntg_frame_data);
ntg_result ntg_stop(ntg_instance*, int64_t);
typedef void (*ntg_connection_change_callback_cb)(ntg_instance*, int64_t, ntg_connection_info, void*);
typedef void (*ntg_frames_callback_cb)(ntg_instance*, int64_t, ntg_stream_mode, ntg_stream_device, const ntg_frame*, size_t, void*);
typedef void (*ntg_signaling_data_callback_cb)(ntg_instance*, int64_t, const uint8_t*, size_t, void*);
ntg_result ntg_on_connection_change_callback(ntg_instance*, ntg_connection_change_callback_cb, void*);
ntg_result ntg_on_frames_callback(ntg_instance*, ntg_frames_callback_cb, void*);
ntg_result ntg_on_signaling_data_callback(ntg_instance*, ntg_signaling_data_callback_cb, void*);
