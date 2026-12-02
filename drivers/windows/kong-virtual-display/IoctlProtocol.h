#pragma once

#include <stdint.h>

#ifndef CTL_CODE
#define CTL_CODE(DeviceType, Function, Method, Access) \
    (((uint32_t)(DeviceType) << 16) | ((uint32_t)(Access) << 14) | ((uint32_t)(Function) << 2) | (uint32_t)(Method))
#endif

#ifndef FILE_DEVICE_VIDEO
#define FILE_DEVICE_VIDEO 0x00000023u
#endif

#ifndef METHOD_BUFFERED
#define METHOD_BUFFERED 0u
#endif

#ifndef FILE_ANY_ACCESS
#define FILE_ANY_ACCESS 0u
#endif

#ifdef __cplusplus
extern "C" {
#endif

// PnP Device Interface GUID exposed by WdfDeviceCreateDeviceInterface:
// {7A6B29E4-4C31-4B8F-9D2A-6E1F8A9C5301}
static const GUID GUID_DEVINTERFACE_KONG_VIRTUAL_DISPLAY = {
    0x7A6B29E4u,
    0x4C31u,
    0x4B8Fu,
    { 0x9Du, 0x2Au, 0x6Eu, 0x1Fu, 0x8Au, 0x9Cu, 0x53u, 0x01u }
};

#define KONG_VDD_SYMBOLIC_NAME_SYS L"\\DosDevices\\KongVirtualDisplay"
#define KONG_VDD_DEVICE_PATH       L"\\\\.\\KongVirtualDisplay"
#define KONG_VDD_PIPE_NAME         L"\\\\.\\pipe\\KongVirtualDisplay"

#define KONG_VDD_MAGIC             0x4444564Bu /* 'KVDD' little-endian */
#define KONG_VDD_VERSION           1u

#define KONG_VDD_MAX_MONITORS      4u
#define KONG_VDD_REMOVE_ALL        0xFFFFFFFFu

#define KONG_VDD_MIN_WIDTH         640u
#define KONG_VDD_MAX_WIDTH         3840u
#define KONG_VDD_MIN_HEIGHT        480u
#define KONG_VDD_MAX_HEIGHT        2160u
#define KONG_VDD_MIN_HZ            30u
#define KONG_VDD_MAX_HZ            120u

#define IOCTL_KONG_VDD_ENSURE_MONITOR CTL_CODE(FILE_DEVICE_VIDEO, 0x800u, METHOD_BUFFERED, FILE_ANY_ACCESS)
#define IOCTL_KONG_VDD_REMOVE_MONITOR CTL_CODE(FILE_DEVICE_VIDEO, 0x801u, METHOD_BUFFERED, FILE_ANY_ACCESS)
#define IOCTL_KONG_VDD_QUERY_STATE    CTL_CODE(FILE_DEVICE_VIDEO, 0x802u, METHOD_BUFFERED, FILE_ANY_ACCESS)
#define IOCTL_KONG_VDD_PING           CTL_CODE(FILE_DEVICE_VIDEO, 0x803u, METHOD_BUFFERED, FILE_ANY_ACCESS)

typedef struct KongVddMonitorSpec {
    uint32_t magic;
    uint32_t version;
    uint32_t connector_index;
    uint32_t width;
    uint32_t height;
    uint32_t refresh_hz;
    uint32_t hidpi;
    uint32_t flags;
} KongVddMonitorSpec;

typedef struct KongVddRemoveSpec {
    uint32_t magic;
    uint32_t version;
    uint32_t connector_index;
    uint32_t flags;
} KongVddRemoveSpec;

typedef struct KongVddStateResponse {
    uint32_t magic;
    uint32_t version;
    uint32_t active_count;
    uint32_t connector_index;
    uint32_t width;
    uint32_t height;
    uint32_t refresh_hz;
    uint32_t hidpi;
} KongVddStateResponse;

#ifdef __cplusplus
static_assert(sizeof(KongVddMonitorSpec) == 32, "KongVddMonitorSpec ABI mismatch");
static_assert(sizeof(KongVddRemoveSpec) == 16, "KongVddRemoveSpec ABI mismatch");
static_assert(sizeof(KongVddStateResponse) == 32, "KongVddStateResponse ABI mismatch");
static_assert(IOCTL_KONG_VDD_ENSURE_MONITOR == 0x00232000u, "IOCTL_KONG_VDD_ENSURE_MONITOR mismatch");
static_assert(IOCTL_KONG_VDD_REMOVE_MONITOR == 0x00232004u, "IOCTL_KONG_VDD_REMOVE_MONITOR mismatch");
static_assert(IOCTL_KONG_VDD_QUERY_STATE == 0x00232008u, "IOCTL_KONG_VDD_QUERY_STATE mismatch");
static_assert(IOCTL_KONG_VDD_PING == 0x0023200Cu, "IOCTL_KONG_VDD_PING mismatch");
}
#endif
