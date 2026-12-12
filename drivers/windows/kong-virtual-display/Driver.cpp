/*++
Kong Virtual Display Driver (UMDF2 / IddCx 1.4+)
Exposes dynamic headless virtual display creation, resize (up to 4K@60/120Hz),
and teardown via IoctlProtocol.h without phantom monitors when idle.
--*/

#include "Driver.h"

#include <algorithm>
#include <cstring>

using namespace Kong::VirtualDisplay;
using namespace Microsoft::WRL;

namespace
{
    constexpr BYTE kEdidHeader[8] = { 0x00, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0x00 };

    constexpr DisplayModeEntry kStandardModes[] = {
        { 3840, 2160, 120 },
        { 3840, 2160,  60 },
        { 2560, 1600, 120 },
        { 2560, 1600,  60 },
        { 2560, 1440, 120 },
        { 2560, 1440,  60 },
        { 1920, 1200,  60 },
        { 1920, 1080, 120 },
        { 1920, 1080,  60 },
        { 1600,  900,  60 },
        { 1280,  720,  60 },
    };

    inline void FillSignalInfo(
        DISPLAYCONFIG_VIDEO_SIGNAL_INFO& mode,
        DWORD width,
        DWORD height,
        DWORD vsync,
        bool isMonitorMode)
    {
        mode.totalSize.cx = mode.activeSize.cx = width;
        mode.totalSize.cy = mode.activeSize.cy = height;
        mode.AdditionalSignalInfo.vSyncFreqDivider = isMonitorMode ? 0 : 1;
        mode.AdditionalSignalInfo.videoStandard = 255;
        mode.vSyncFreq.Numerator = vsync;
        mode.vSyncFreq.Denominator = 1;
        mode.hSyncFreq.Numerator = vsync * height;
        mode.hSyncFreq.Denominator = 1;
        mode.scanLineOrdering = DISPLAYCONFIG_SCANLINE_ORDERING_PROGRESSIVE;
        mode.pixelRate = static_cast<UINT64>(vsync) * static_cast<UINT64>(width) * static_cast<UINT64>(height);
    }

    inline IDDCX_MONITOR_MODE CreateIddCxMonitorMode(
        DWORD width,
        DWORD height,
        DWORD vsync,
        IDDCX_MONITOR_MODE_ORIGIN origin = IDDCX_MONITOR_MODE_ORIGIN_DRIVER)
    {
        IDDCX_MONITOR_MODE mode = {};
        mode.Size = sizeof(mode);
        mode.Origin = origin;
        FillSignalInfo(mode.MonitorVideoSignalInfo, width, height, vsync, true);
        return mode;
    }

    inline IDDCX_TARGET_MODE CreateIddCxTargetMode(DWORD width, DWORD height, DWORD vsync)
    {
        IDDCX_TARGET_MODE mode = {};
        mode.Size = sizeof(mode);
        FillSignalInfo(mode.TargetVideoSignalInfo.targetVideoSignalInfo, width, height, vsync, false);
        return mode;
    }

    inline bool ValidateMonitorSpec(const KongVddMonitorSpec& spec)
    {
        if (spec.magic != KONG_VDD_MAGIC || spec.version != KONG_VDD_VERSION)
        {
            return false;
        }
        if (spec.connector_index >= KONG_VDD_MAX_MONITORS)
        {
            return false;
        }
        if (spec.width < KONG_VDD_MIN_WIDTH || spec.width > KONG_VDD_MAX_WIDTH || (spec.width & 1u) != 0)
        {
            return false;
        }
        if (spec.height < KONG_VDD_MIN_HEIGHT || spec.height > KONG_VDD_MAX_HEIGHT || (spec.height & 1u) != 0)
        {
            return false;
        }
        if (spec.refresh_hz < KONG_VDD_MIN_HZ || spec.refresh_hz > KONG_VDD_MAX_HZ)
        {
            return false;
        }
        return true;
    }

    inline bool SameMonitorSpec(const KongVddMonitorSpec& a, const KongVddMonitorSpec& b)
    {
        return a.connector_index == b.connector_index
            && a.width == b.width
            && a.height == b.height
            && a.refresh_hz == b.refresh_hz
            && (a.hidpi != 0) == (b.hidpi != 0);
    }
}

extern "C" DRIVER_INITIALIZE DriverEntry;

EVT_WDF_DRIVER_DEVICE_ADD KongVddDeviceAdd;
EVT_WDF_DEVICE_D0_ENTRY KongVddDeviceD0Entry;

EVT_IDD_CX_DEVICE_IO_CONTROL KongVddIoDeviceControl;
EVT_IDD_CX_ADAPTER_INIT_FINISHED KongVddAdapterInitFinished;
EVT_IDD_CX_ADAPTER_COMMIT_MODES KongVddAdapterCommitModes;

EVT_IDD_CX_PARSE_MONITOR_DESCRIPTION KongVddParseMonitorDescription;
EVT_IDD_CX_MONITOR_GET_DEFAULT_DESCRIPTION_MODES KongVddMonitorGetDefaultModes;
EVT_IDD_CX_MONITOR_QUERY_TARGET_MODES KongVddMonitorQueryModes;

EVT_IDD_CX_MONITOR_ASSIGN_SWAPCHAIN KongVddMonitorAssignSwapChain;
EVT_IDD_CX_MONITOR_UNASSIGN_SWAPCHAIN KongVddMonitorUnassignSwapChain;

struct IndirectDeviceContextWrapper
{
    IndirectDeviceContext* pContext;

    void Cleanup()
    {
        delete pContext;
        pContext = nullptr;
    }
};

struct IndirectMonitorContextWrapper
{
    IndirectMonitorContext* pContext;

    void Cleanup()
    {
        delete pContext;
        pContext = nullptr;
    }
};

WDF_DECLARE_CONTEXT_TYPE(IndirectDeviceContextWrapper);
WDF_DECLARE_CONTEXT_TYPE(IndirectMonitorContextWrapper);

void Kong::VirtualDisplay::BuildEdid14Block(
    uint32_t width,
    uint32_t height,
    uint32_t refreshHz,
    uint32_t hidpi,
    uint32_t connectorIndex,
    _Out_writes_(128) BYTE* outEdid)
{
    std::memset(outEdid, 0, 128);
    std::memcpy(outEdid, kEdidHeader, sizeof(kEdidHeader));

    // Manufacturer ID "KVD" (big-endian compressed 5-bit ASCII: K=11, V=22, D=4).
    const WORD mfgId = static_cast<WORD>((11u << 10) | (22u << 5) | 4u);
    outEdid[8] = static_cast<BYTE>((mfgId >> 8) & 0xFFu);
    outEdid[9] = static_cast<BYTE>(mfgId & 0xFFu);
    outEdid[10] = static_cast<BYTE>('K');
    outEdid[11] = static_cast<BYTE>('V');

    const uint32_t serial = 0x4B560000u | (connectorIndex & 0xFFu);
    outEdid[12] = static_cast<BYTE>(serial & 0xFFu);
    outEdid[13] = static_cast<BYTE>((serial >> 8) & 0xFFu);
    outEdid[14] = static_cast<BYTE>((serial >> 16) & 0xFFu);
    outEdid[15] = static_cast<BYTE>((serial >> 24) & 0xFFu);
    outEdid[16] = 1;  // Manufacture week
    outEdid[17] = 36; // Year 1990 + 36 = 2026
    outEdid[18] = 1;  // EDID version 1.4
    outEdid[19] = 4;

    outEdid[20] = 0xA5; // Digital input, 8-bit color depth, DisplayPort
    // Target ~210 DPI for HiDPI virtual displays or ~96 DPI for standard virtual displays.
    const uint32_t dpi = (hidpi != 0) ? 210u : 96u;
    const uint32_t physMmW = std::clamp((width * 254u) / (dpi * 10u), 160u, 1200u);
    const uint32_t physMmH = std::clamp((height * 254u) / (dpi * 10u), 90u, 700u);
    outEdid[21] = static_cast<BYTE>(std::clamp(physMmW / 10u, 16u, 120u));
    outEdid[22] = static_cast<BYTE>(std::clamp(physMmH / 10u, 9u, 70u));
    outEdid[23] = 120;  // Gamma 2.20
    outEdid[24] = 0x26; // RGB 4:4:4 + Preferred Timing Mode + Continuous Frequency

    // Standard sRGB chromaticity defaults.
    constexpr BYTE kChroma[10] = { 0xEE, 0x91, 0xA3, 0x54, 0x4C, 0x99, 0x26, 0x0F, 0x50, 0x54 };
    std::memcpy(&outEdid[25], kChroma, sizeof(kChroma));
    std::memset(&outEdid[38], 0x01, 16);

    // Descriptor 1 (bytes 54..71): VESA Detailed Timing Descriptor for preferred (width x height).
    const uint32_t hBlank = 160u;
    const uint32_t vBlank = 45u;
    const uint64_t totalPixels = static_cast<uint64_t>(width + hBlank) * static_cast<uint64_t>(height + vBlank);
    const uint64_t pclk10Khz = std::clamp<uint64_t>((totalPixels * refreshHz) / 10000ULL, 1000ULL, 65535ULL);
    BYTE* dtd = &outEdid[54];
    dtd[0] = static_cast<BYTE>(pclk10Khz & 0xFFu);
    dtd[1] = static_cast<BYTE>((pclk10Khz >> 8) & 0xFFu);
    dtd[2] = static_cast<BYTE>(width & 0xFFu);
    dtd[3] = static_cast<BYTE>(hBlank & 0xFFu);
    dtd[4] = static_cast<BYTE>((((width >> 8) & 0x0Fu) << 4) | ((hBlank >> 8) & 0x0Fu));
    dtd[5] = static_cast<BYTE>(height & 0xFFu);
    dtd[6] = static_cast<BYTE>(vBlank & 0xFFu);
    dtd[7] = static_cast<BYTE>((((height >> 8) & 0x0Fu) << 4) | ((vBlank >> 8) & 0x0Fu));
    dtd[8] = 48;  // H sync offset
    dtd[9] = 32;  // H sync width
    dtd[10] = 0x35; // V sync offset/width
    dtd[12] = static_cast<BYTE>(physMmW & 0xFFu);
    dtd[13] = static_cast<BYTE>(physMmH & 0xFFu);
    dtd[14] = static_cast<BYTE>((((physMmW >> 8) & 0x0Fu) << 4) | ((physMmH >> 8) & 0x0Fu));
    dtd[17] = 0x18; // Non-interlaced, digital separate sync

    // Descriptor 2 (bytes 72..89): Manufacturer Specified Data (0x0F) holding exact lossless mode.
    BYTE* custom = &outEdid[72];
    custom[3] = 0x0F;
    custom[5] = 'K';
    custom[6] = 'V';
    custom[7] = 'D';
    custom[8] = static_cast<BYTE>((width >> 8) & 0xFFu);
    custom[9] = static_cast<BYTE>(width & 0xFFu);
    custom[10] = static_cast<BYTE>((height >> 8) & 0xFFu);
    custom[11] = static_cast<BYTE>(height & 0xFFu);
    custom[12] = static_cast<BYTE>(refreshHz & 0xFFu);
    custom[13] = static_cast<BYTE>(hidpi ? 1u : 0u);
    custom[14] = static_cast<BYTE>(connectorIndex & 0xFFu);

    // Descriptor 3 (bytes 90..107): Monitor Range Limits (0xFD).
    BYTE* range = &outEdid[90];
    range[3] = 0xFD;
    range[5] = KONG_VDD_MIN_HZ;
    range[6] = KONG_VDD_MAX_HZ;
    range[7] = 24;
    range[8] = 255;
    range[9] = 120; // Max pixel clock = 1200 MHz
    range[11] = 0x0A;

    // Descriptor 4 (bytes 108..125): Display Product Name (0xFC).
    constexpr BYTE kNameDesc[18] = {
        0x00, 0x00, 0x00, 0xFC, 0x00,
        'K', 'o', 'n', 'g', ' ', 'V', 'i', 'r', 't', 'u', 'a', 'l', 0x0A
    };
    std::memcpy(&outEdid[108], kNameDesc, sizeof(kNameDesc));

    uint32_t sum = 0;
    for (size_t i = 0; i < 127; ++i)
    {
        sum += outEdid[i];
    }
    outEdid[127] = static_cast<BYTE>((256u - (sum & 0xFFu)) & 0xFFu);
}

bool Kong::VirtualDisplay::ParseCustomModeFromEdid14(
    _In_reads_(dataSize) const BYTE* data,
    size_t dataSize,
    _Out_ DisplayModeEntry* outMode)
{
    if (data == nullptr || outMode == nullptr || dataSize < 128)
    {
        return false;
    }
    if (std::memcmp(data, kEdidHeader, sizeof(kEdidHeader)) != 0)
    {
        return false;
    }
    const BYTE* custom = &data[72];
    if (custom[0] == 0x00 && custom[1] == 0x00 && custom[2] == 0x00 && custom[3] == 0x0F
        && custom[5] == 'K' && custom[6] == 'V' && custom[7] == 'D')
    {
        const DWORD w = (static_cast<DWORD>(custom[8]) << 8) | static_cast<DWORD>(custom[9]);
        const DWORD h = (static_cast<DWORD>(custom[10]) << 8) | static_cast<DWORD>(custom[11]);
        const DWORD hz = static_cast<DWORD>(custom[12]);
        if (w >= KONG_VDD_MIN_WIDTH && w <= KONG_VDD_MAX_WIDTH
            && h >= KONG_VDD_MIN_HEIGHT && h <= KONG_VDD_MAX_HEIGHT
            && hz >= KONG_VDD_MIN_HZ && hz <= KONG_VDD_MAX_HZ)
        {
            *outMode = DisplayModeEntry{ w, h, hz };
            return true;
        }
    }
    return false;
}

std::vector<DisplayModeEntry> Kong::VirtualDisplay::BuildSupportedModesForSpec(
    uint32_t width,
    uint32_t height,
    uint32_t refreshHz)
{
    std::vector<DisplayModeEntry> modes;
    modes.reserve(ARRAYSIZE(kStandardModes) + 1);
    if (width >= KONG_VDD_MIN_WIDTH && height >= KONG_VDD_MIN_HEIGHT
        && refreshHz >= KONG_VDD_MIN_HZ && refreshHz <= KONG_VDD_MAX_HZ)
    {
        modes.push_back(DisplayModeEntry{ width, height, refreshHz });
    }
    for (const auto& stdMode : kStandardModes)
    {
        const bool exists = std::any_of(modes.begin(), modes.end(), [&](const DisplayModeEntry& m) {
            return m.Width == stdMode.Width && m.Height == stdMode.Height && m.VSync == stdMode.VSync;
        });
        if (!exists)
        {
            modes.push_back(stdMode);
        }
    }
    return modes;
}

extern "C" BOOL WINAPI DllMain(
    _In_ HINSTANCE hInstance,
    _In_ UINT dwReason,
    _In_opt_ LPVOID lpReserved)
{
    UNREFERENCED_PARAMETER(hInstance);
    UNREFERENCED_PARAMETER(dwReason);
    UNREFERENCED_PARAMETER(lpReserved);
    return TRUE;
}

_Use_decl_annotations_
extern "C" NTSTATUS DriverEntry(
    PDRIVER_OBJECT pDriverObject,
    PUNICODE_STRING pRegistryPath)
{
    WDF_DRIVER_CONFIG config;
    WDF_OBJECT_ATTRIBUTES attributes;
    WDF_OBJECT_ATTRIBUTES_INIT(&attributes);
    WDF_DRIVER_CONFIG_INIT(&config, KongVddDeviceAdd);

    return WdfDriverCreate(pDriverObject, pRegistryPath, &attributes, &config, WDF_NO_HANDLE);
}

_Use_decl_annotations_
NTSTATUS KongVddDeviceAdd(WDFDRIVER driver, PWDFDEVICE_INIT pDeviceInit)
{
    UNREFERENCED_PARAMETER(driver);

    WDF_PNPPOWER_EVENT_CALLBACKS pnpPowerCallbacks;
    WDF_PNPPOWER_EVENT_CALLBACKS_INIT(&pnpPowerCallbacks);
    pnpPowerCallbacks.EvtDeviceD0Entry = KongVddDeviceD0Entry;
    WdfDeviceInitSetPnpPowerEventCallbacks(pDeviceInit, &pnpPowerCallbacks);

    IDD_CX_CLIENT_CONFIG iddConfig;
    IDD_CX_CLIENT_CONFIG_INIT(&iddConfig);

    iddConfig.EvtIddCxDeviceIoControl = KongVddIoDeviceControl;
    iddConfig.EvtIddCxAdapterInitFinished = KongVddAdapterInitFinished;
    iddConfig.EvtIddCxParseMonitorDescription = KongVddParseMonitorDescription;
    iddConfig.EvtIddCxMonitorGetDefaultDescriptionModes = KongVddMonitorGetDefaultModes;
    iddConfig.EvtIddCxMonitorQueryTargetModes = KongVddMonitorQueryModes;
    iddConfig.EvtIddCxAdapterCommitModes = KongVddAdapterCommitModes;
    iddConfig.EvtIddCxMonitorAssignSwapChain = KongVddMonitorAssignSwapChain;
    iddConfig.EvtIddCxMonitorUnassignSwapChain = KongVddMonitorUnassignSwapChain;

    NTSTATUS status = IddCxDeviceInitConfig(pDeviceInit, &iddConfig);
    if (!NT_SUCCESS(status))
    {
        return status;
    }

    WDF_OBJECT_ATTRIBUTES attr;
    WDF_OBJECT_ATTRIBUTES_INIT_CONTEXT_TYPE(&attr, IndirectDeviceContextWrapper);
    attr.EvtCleanupCallback = [](WDFOBJECT object) {
        auto* pCtx = WdfObjectGet_IndirectDeviceContextWrapper(object);
        if (pCtx != nullptr)
        {
            pCtx->Cleanup();
        }
    };

    WDFDEVICE device = nullptr;
    status = WdfDeviceCreate(&pDeviceInit, &attr, &device);
    if (!NT_SUCCESS(status))
    {
        return status;
    }

    status = IddCxDeviceInitialize(device);
    if (!NT_SUCCESS(status))
    {
        return status;
    }

    auto* pContext = WdfObjectGet_IndirectDeviceContextWrapper(device);
    pContext->pContext = new IndirectDeviceContext(device);

    // Expose both PnP device interface GUID and symbolic link for Winhost.dll discovery.
    // Returning a failure from EvtDeviceAdd makes the framework delete the device
    // object and run its cleanup callback, releasing partially created state.
    status = WdfDeviceCreateDeviceInterface(device, &GUID_DEVINTERFACE_KONG_VIRTUAL_DISPLAY, nullptr);
    if (!NT_SUCCESS(status))
    {
        return status;
    }
    DECLARE_CONST_UNICODE_STRING(symbolicLink, KONG_VDD_SYMBOLIC_NAME_SYS);
    status = WdfDeviceCreateSymbolicLink(device, &symbolicLink);
    if (!NT_SUCCESS(status))
    {
        return status;
    }

    return STATUS_SUCCESS;
}

_Use_decl_annotations_
NTSTATUS KongVddDeviceD0Entry(WDFDEVICE device, WDF_POWER_DEVICE_STATE previousState)
{
    UNREFERENCED_PARAMETER(previousState);

    auto* pContext = WdfObjectGet_IndirectDeviceContextWrapper(device);
    if (pContext != nullptr && pContext->pContext != nullptr)
    {
        pContext->pContext->InitAdapter();
    }
    return STATUS_SUCCESS;
}

Direct3DDevice::Direct3DDevice(LUID adapterLuid) : AdapterLuid(adapterLuid) {}
Direct3DDevice::Direct3DDevice() : AdapterLuid{} {}

HRESULT Direct3DDevice::Init()
{
    HRESULT hr = CreateDXGIFactory2(0, IID_PPV_ARGS(&DxgiFactory));
    if (FAILED(hr))
    {
        return hr;
    }
    hr = DxgiFactory->EnumAdapterByLuid(AdapterLuid, IID_PPV_ARGS(&Adapter));
    if (FAILED(hr))
    {
        return hr;
    }
    return D3D11CreateDevice(
        Adapter.Get(),
        D3D_DRIVER_TYPE_UNKNOWN,
        nullptr,
        D3D11_CREATE_DEVICE_BGRA_SUPPORT,
        nullptr,
        0,
        D3D11_SDK_VERSION,
        &Device,
        nullptr,
        &DeviceContext);
}

SwapChainProcessor::SwapChainProcessor(
    IDDCX_SWAPCHAIN hSwapChain,
    std::shared_ptr<Direct3DDevice> device,
    HANDLE newFrameEvent)
    : m_hSwapChain(hSwapChain)
    , m_Device(std::move(device))
    , m_hAvailableBufferEvent(newFrameEvent)
{
    m_hTerminateEvent.Attach(CreateEventW(nullptr, FALSE, FALSE, nullptr));
    if (m_hTerminateEvent.IsValid())
    {
        m_hThread.Attach(CreateThread(nullptr, 0, RunThread, this, 0, nullptr));
    }
}

SwapChainProcessor::~SwapChainProcessor()
{
    if (m_hTerminateEvent.IsValid())
    {
        SetEvent(m_hTerminateEvent.Get());
    }
    if (m_hThread.IsValid())
    {
        WaitForSingleObject(m_hThread.Get(), INFINITE);
    }
}

DWORD CALLBACK SwapChainProcessor::RunThread(LPVOID argument)
{
    reinterpret_cast<SwapChainProcessor*>(argument)->Run();
    return 0;
}

void SwapChainProcessor::Run()
{
    DWORD avTask = 0;
    HANDLE avTaskHandle = AvSetMmThreadCharacteristicsW(L"Distribution", &avTask);

    RunCore();

    if (m_hSwapChain != nullptr)
    {
        WdfObjectDelete(reinterpret_cast<WDFOBJECT>(m_hSwapChain));
        m_hSwapChain = nullptr;
    }
    if (avTaskHandle != nullptr)
    {
        AvRevertMmThreadCharacteristics(avTaskHandle);
    }
}

void SwapChainProcessor::RunCore()
{
    ComPtr<IDXGIDevice> dxgiDevice;
    if (FAILED(m_Device->Device.As(&dxgiDevice)))
    {
        return;
    }

    IDARG_IN_SWAPCHAINSETDEVICE setDevice = {};
    setDevice.pDevice = dxgiDevice.Get();
    if (FAILED(IddCxSwapChainSetDevice(m_hSwapChain, &setDevice)))
    {
        return;
    }

    for (;;)
    {
        ComPtr<IDXGIResource> acquiredBuffer;
        IDARG_OUT_RELEASEANDACQUIREBUFFER buffer = {};
        HRESULT hr = IddCxSwapChainReleaseAndAcquireBuffer(m_hSwapChain, &buffer);

        if (hr == E_PENDING)
        {
            HANDLE waitHandles[] = { m_hAvailableBufferEvent, m_hTerminateEvent.Get() };
            const DWORD waitRes = WaitForMultipleObjects(ARRAYSIZE(waitHandles), waitHandles, FALSE, 100);
            if (waitRes == WAIT_OBJECT_0 || waitRes == WAIT_TIMEOUT)
            {
                continue;
            }
            break;
        }
        else if (SUCCEEDED(hr))
        {
            // Release surface immediately so DWM retains scan-out ownership and
            // DXGI Desktop Duplication in Winhost.dll captures zero-copy VRAM frames.
            acquiredBuffer.Attach(buffer.MetaData.pSurface);
            acquiredBuffer.Reset();

            hr = IddCxSwapChainFinishedProcessingFrame(m_hSwapChain);
            if (FAILED(hr))
            {
                break;
            }
        }
        else
        {
            break;
        }
    }
}

IndirectMonitorContext::IndirectMonitorContext(_In_ IDDCX_MONITOR monitor)
    : m_Monitor(monitor)
{
    InitializeCriticalSection(&m_Lock);
}

IndirectMonitorContext::~IndirectMonitorContext()
{
    m_ProcessingThread.reset();
    DeleteCriticalSection(&m_Lock);
}

void IndirectMonitorContext::AssignSwapChain(IDDCX_SWAPCHAIN swapChain, LUID renderAdapter, HANDLE newFrameEvent)
{
    m_ProcessingThread.reset();
    auto device = std::make_shared<Direct3DDevice>(renderAdapter);
    if (FAILED(device->Init()))
    {
        WdfObjectDelete(reinterpret_cast<WDFOBJECT>(swapChain));
        return;
    }
    auto processor = std::make_unique<SwapChainProcessor>(swapChain, std::move(device), newFrameEvent);
    if (!processor->IsValid())
    {
        // No worker thread was created to own the swap chain, so release it here
        // instead of leaking it (Run, which normally deletes it, never starts).
        WdfObjectDelete(reinterpret_cast<WDFOBJECT>(swapChain));
        return;
    }
    m_ProcessingThread = std::move(processor);
}

void IndirectMonitorContext::UnassignSwapChain()
{
    m_ProcessingThread.reset();
}

void IndirectMonitorContext::SetTargetSpec(const KongVddMonitorSpec& spec)
{
    EnterCriticalSection(&m_Lock);
    m_TargetSpec = spec;
    LeaveCriticalSection(&m_Lock);
}

KongVddMonitorSpec IndirectMonitorContext::GetTargetSpec() const
{
    EnterCriticalSection(&m_Lock);
    const KongVddMonitorSpec copy = m_TargetSpec;
    LeaveCriticalSection(&m_Lock);
    return copy;
}

IndirectDeviceContext::IndirectDeviceContext(_In_ WDFDEVICE wdfDevice)
    : m_WdfDevice(wdfDevice)
{
    InitializeCriticalSection(&m_Lock);
}

IndirectDeviceContext::~IndirectDeviceContext()
{
    EnterCriticalSection(&m_Lock);
    for (auto& slot : m_Slots)
    {
        (void)DepartMonitorSlot(slot);
    }
    LeaveCriticalSection(&m_Lock);
    DeleteCriticalSection(&m_Lock);
}

void IndirectDeviceContext::InitAdapter()
{
    IDDCX_ADAPTER_CAPS adapterCaps = {};
    adapterCaps.Size = sizeof(adapterCaps);
    adapterCaps.MaxMonitorsSupported = KONG_VDD_MAX_MONITORS;
    adapterCaps.EndPointDiagnostics.Size = sizeof(adapterCaps.EndPointDiagnostics);
    adapterCaps.EndPointDiagnostics.GammaSupport = IDDCX_FEATURE_IMPLEMENTATION_NONE;
    adapterCaps.EndPointDiagnostics.TransmissionType = IDDCX_TRANSMISSION_TYPE_WIRED_OTHER;
    adapterCaps.EndPointDiagnostics.pEndPointFriendlyName = L"Kong Virtual Display";
    adapterCaps.EndPointDiagnostics.pEndPointManufacturerName = L"Kong";
    adapterCaps.EndPointDiagnostics.pEndPointModelName = L"Kong IddCx Virtual Display";

    IDDCX_ENDPOINT_VERSION version = {};
    version.Size = sizeof(version);
    version.MajorVer = 1;
    adapterCaps.EndPointDiagnostics.pFirmwareVersion = &version;
    adapterCaps.EndPointDiagnostics.pHardwareVersion = &version;

    WDF_OBJECT_ATTRIBUTES attr;
    WDF_OBJECT_ATTRIBUTES_INIT_CONTEXT_TYPE(&attr, IndirectDeviceContextWrapper);

    IDARG_IN_ADAPTER_INIT adapterInit = {};
    adapterInit.WdfDevice = m_WdfDevice;
    adapterInit.pCaps = &adapterCaps;
    adapterInit.ObjectAttributes = &attr;

    IDARG_OUT_ADAPTER_INIT adapterInitOut = {};
    const NTSTATUS status = IddCxAdapterInitAsync(&adapterInit, &adapterInitOut);
    if (NT_SUCCESS(status))
    {
        EnterCriticalSection(&m_Lock);
        m_Adapter = adapterInitOut.AdapterObject;
        auto* pCtx = WdfObjectGet_IndirectDeviceContextWrapper(adapterInitOut.AdapterObject);
        pCtx->pContext = this;
        LeaveCriticalSection(&m_Lock);
    }
}

void IndirectDeviceContext::FinishAdapterInit(NTSTATUS initStatus)
{
    EnterCriticalSection(&m_Lock);
    // Keep 0 phantom virtual monitors attached until Winhost.dll sends ENSURE_MONITOR.
    m_AdapterReady = NT_SUCCESS(initStatus);
    LeaveCriticalSection(&m_Lock);
}

UINT IndirectDeviceContext::CountActiveLocked() const
{
    UINT count = 0;
    for (const auto& s : m_Slots)
    {
        if (s.Active)
        {
            ++count;
        }
    }
    return count;
}

void IndirectDeviceContext::FillStateLocked(uint32_t connectorIndex, _Out_ KongVddStateResponse* outState) const
{
    std::memset(outState, 0, sizeof(*outState));
    outState->magic = KONG_VDD_MAGIC;
    outState->version = KONG_VDD_VERSION;
    outState->active_count = CountActiveLocked();
    outState->connector_index = connectorIndex;
    if (connectorIndex < KONG_VDD_MAX_MONITORS && m_Slots[connectorIndex].Active)
    {
        const auto& spec = m_Slots[connectorIndex].Spec;
        outState->width = spec.width;
        outState->height = spec.height;
        outState->refresh_hz = spec.refresh_hz;
        outState->hidpi = spec.hidpi;
    }
}

NTSTATUS IndirectDeviceContext::DepartMonitorSlot(VirtualMonitorSlot& slot)
{
    if (!slot.Active || slot.Monitor == nullptr)
    {
        slot.Active = false;
        slot.Monitor = nullptr;
        return STATUS_SUCCESS;
    }
    IDDCX_MONITOR monitor = slot.Monitor;
    slot.Monitor = nullptr;
    slot.Active = false;
    slot.Spec = {};
    const NTSTATUS status = IddCxMonitorDeparture(monitor);
    // IddCxMonitorDeparture only notifies the OS; the monitor WDF object remains
    // owned by the driver and must be deleted to run its context cleanup callback.
    WdfObjectDelete(reinterpret_cast<WDFOBJECT>(monitor));
    return status;
}

NTSTATUS IndirectDeviceContext::CreateAndArriveMonitor(UINT connectorIndex, const KongVddMonitorSpec& spec)
{
    auto& slot = m_Slots[connectorIndex];
    BuildEdid14Block(spec.width, spec.height, spec.refresh_hz, spec.hidpi, connectorIndex, slot.Edid.data());
    const GUID zeroGuid = {};
    if (IsEqualGUID(slot.ContainerId, zeroGuid))
    {
        CoCreateGuid(&slot.ContainerId);
    }

    WDF_OBJECT_ATTRIBUTES attr;
    WDF_OBJECT_ATTRIBUTES_INIT_CONTEXT_TYPE(&attr, IndirectMonitorContextWrapper);
    attr.EvtCleanupCallback = [](WDFOBJECT object) {
        auto* pCtx = WdfObjectGet_IndirectMonitorContextWrapper(object);
        if (pCtx != nullptr)
        {
            pCtx->Cleanup();
        }
    };

    IDDCX_MONITOR_INFO monitorInfo = {};
    monitorInfo.Size = sizeof(monitorInfo);
    monitorInfo.MonitorType = DISPLAYCONFIG_OUTPUT_TECHNOLOGY_DISPLAYPORT_EXTERNAL;
    monitorInfo.ConnectorIndex = connectorIndex;
    monitorInfo.MonitorDescription.Size = sizeof(monitorInfo.MonitorDescription);
    monitorInfo.MonitorDescription.Type = IDDCX_MONITOR_DESCRIPTION_TYPE_EDID;
    monitorInfo.MonitorDescription.DataSize = static_cast<UINT>(slot.Edid.size());
    monitorInfo.MonitorDescription.pData = slot.Edid.data();
    monitorInfo.MonitorContainerId = slot.ContainerId;

    IDARG_IN_MONITORCREATE monitorCreate = {};
    monitorCreate.ObjectAttributes = &attr;
    monitorCreate.pMonitorInfo = &monitorInfo;

    IDARG_OUT_MONITORCREATE monitorCreateOut = {};
    NTSTATUS status = IddCxMonitorCreate(m_Adapter, &monitorCreate, &monitorCreateOut);
    if (!NT_SUCCESS(status))
    {
        return status;
    }

    auto* pMonWrapper = WdfObjectGet_IndirectMonitorContextWrapper(monitorCreateOut.MonitorObject);
    auto* pMonCtx = new IndirectMonitorContext(monitorCreateOut.MonitorObject);
    pMonCtx->SetTargetSpec(spec);
    pMonWrapper->pContext = pMonCtx;

    IDARG_OUT_MONITORARRIVAL arrivalOut = {};
    status = IddCxMonitorArrival(monitorCreateOut.MonitorObject, &arrivalOut);
    if (!NT_SUCCESS(status))
    {
        // The monitor never arrived, so departure is not valid. Delete the WDF
        // object so its cleanup callback releases the monitor context.
        WdfObjectDelete(reinterpret_cast<WDFOBJECT>(monitorCreateOut.MonitorObject));
        return status;
    }

    slot.Active = true;
    slot.Monitor = monitorCreateOut.MonitorObject;
    slot.Spec = spec;
    return STATUS_SUCCESS;
}

NTSTATUS IndirectDeviceContext::EnsureMonitor(const KongVddMonitorSpec& spec, _Out_ KongVddStateResponse* outState)
{
    if (outState == nullptr || !ValidateMonitorSpec(spec))
    {
        return STATUS_INVALID_PARAMETER;
    }

    EnterCriticalSection(&m_Lock);
    if (!m_AdapterReady || m_Adapter == nullptr)
    {
        LeaveCriticalSection(&m_Lock);
        return STATUS_DEVICE_NOT_READY;
    }

    auto& slot = m_Slots[spec.connector_index];
    if (slot.Active && slot.Monitor != nullptr)
    {
        if (SameMonitorSpec(slot.Spec, spec))
        {
            FillStateLocked(spec.connector_index, outState);
            LeaveCriticalSection(&m_Lock);
            return STATUS_SUCCESS;
        }

        // Update modes dynamically via IddCxMonitorUpdateModes first; if preferred
        // geometry or HiDPI physical dimensions changed, re-arrive with updated EDID.
        const bool geometryChanged = slot.Spec.width != spec.width
            || slot.Spec.height != spec.height
            || (slot.Spec.hidpi != 0) != (spec.hidpi != 0);

        if (!geometryChanged)
        {
            auto* pMonWrapper = WdfObjectGet_IndirectMonitorContextWrapper(slot.Monitor);
            if (pMonWrapper != nullptr && pMonWrapper->pContext != nullptr)
            {
                pMonWrapper->pContext->SetTargetSpec(spec);
            }
            const auto modes = BuildSupportedModesForSpec(spec.width, spec.height, spec.refresh_hz);
            std::vector<IDDCX_TARGET_MODE> targetModes;
            targetModes.reserve(modes.size());
            for (const auto& m : modes)
            {
                targetModes.push_back(CreateIddCxTargetMode(m.Width, m.Height, m.VSync));
            }
            IDARG_IN_UPDATEMODES updateIn = {};
            updateIn.Reason = IDDCX_UPDATE_REASON_OTHER;
            updateIn.TargetModeCount = static_cast<UINT>(targetModes.size());
            updateIn.pTargetModes = targetModes.data();
            const NTSTATUS upStatus = IddCxMonitorUpdateModes(slot.Monitor, &updateIn);
            if (NT_SUCCESS(upStatus))
            {
                slot.Spec = spec;
                FillStateLocked(spec.connector_index, outState);
                LeaveCriticalSection(&m_Lock);
                return STATUS_SUCCESS;
            }
        }

        const NTSTATUS depStatus = DepartMonitorSlot(slot);
        if (!NT_SUCCESS(depStatus))
        {
            LeaveCriticalSection(&m_Lock);
            return depStatus;
        }
    }

    const NTSTATUS status = CreateAndArriveMonitor(spec.connector_index, spec);
    if (NT_SUCCESS(status))
    {
        FillStateLocked(spec.connector_index, outState);
    }
    LeaveCriticalSection(&m_Lock);
    return status;
}

NTSTATUS IndirectDeviceContext::RemoveMonitor(const KongVddRemoveSpec& req, _Out_ KongVddStateResponse* outState)
{
    if (outState == nullptr || req.magic != KONG_VDD_MAGIC || req.version != KONG_VDD_VERSION)
    {
        return STATUS_INVALID_PARAMETER;
    }

    EnterCriticalSection(&m_Lock);
    NTSTATUS status = STATUS_SUCCESS;
    if (req.connector_index == KONG_VDD_REMOVE_ALL)
    {
        for (auto& slot : m_Slots)
        {
            const NTSTATUS s = DepartMonitorSlot(slot);
            if (!NT_SUCCESS(s))
            {
                status = s;
            }
        }
        FillStateLocked(0, outState);
    }
    else if (req.connector_index < KONG_VDD_MAX_MONITORS)
    {
        status = DepartMonitorSlot(m_Slots[req.connector_index]);
        FillStateLocked(req.connector_index, outState);
    }
    else
    {
        status = STATUS_INVALID_PARAMETER;
    }
    LeaveCriticalSection(&m_Lock);
    return status;
}

NTSTATUS IndirectDeviceContext::QueryState(uint32_t connectorIndex, _Out_ KongVddStateResponse* outState)
{
    if (outState == nullptr)
    {
        return STATUS_INVALID_PARAMETER;
    }
    EnterCriticalSection(&m_Lock);
    FillStateLocked(connectorIndex, outState);
    LeaveCriticalSection(&m_Lock);
    return STATUS_SUCCESS;
}

_Use_decl_annotations_
VOID KongVddIoDeviceControl(
    WDFDEVICE device,
    WDFREQUEST request,
    size_t outputBufferLength,
    size_t inputBufferLength,
    ULONG ioControlCode)
{
    UNREFERENCED_PARAMETER(outputBufferLength);
    UNREFERENCED_PARAMETER(inputBufferLength);

    auto* pWrapper = WdfObjectGet_IndirectDeviceContextWrapper(device);
    if (pWrapper == nullptr || pWrapper->pContext == nullptr)
    {
        WdfRequestComplete(request, STATUS_INVALID_DEVICE_STATE);
        return;
    }

    IndirectDeviceContext* ctx = pWrapper->pContext;
    NTSTATUS status = STATUS_INVALID_DEVICE_REQUEST;
    ULONG_PTR bytesWritten = 0;

    switch (ioControlCode)
    {
    case IOCTL_KONG_VDD_PING:
    {
        KongVddStateResponse* resp = nullptr;
        size_t outSize = 0;
        status = WdfRequestRetrieveOutputBuffer(request, sizeof(KongVddStateResponse), reinterpret_cast<PVOID*>(&resp), &outSize);
        if (NT_SUCCESS(status))
        {
            status = ctx->QueryState(0, resp);
            if (NT_SUCCESS(status))
            {
                bytesWritten = sizeof(KongVddStateResponse);
            }
        }
        break;
    }
    case IOCTL_KONG_VDD_QUERY_STATE:
    {
        KongVddStateResponse* resp = nullptr;
        size_t outSize = 0;
        status = WdfRequestRetrieveOutputBuffer(request, sizeof(KongVddStateResponse), reinterpret_cast<PVOID*>(&resp), &outSize);
        if (NT_SUCCESS(status))
        {
            status = ctx->QueryState(0, resp);
            if (NT_SUCCESS(status))
            {
                bytesWritten = sizeof(KongVddStateResponse);
            }
        }
        break;
    }
    case IOCTL_KONG_VDD_ENSURE_MONITOR:
    {
        KongVddMonitorSpec* inSpec = nullptr;
        KongVddStateResponse* outResp = nullptr;
        size_t inSize = 0;
        size_t outSize = 0;
        status = WdfRequestRetrieveInputBuffer(request, sizeof(KongVddMonitorSpec), reinterpret_cast<PVOID*>(&inSpec), &inSize);
        if (NT_SUCCESS(status))
        {
            status = WdfRequestRetrieveOutputBuffer(request, sizeof(KongVddStateResponse), reinterpret_cast<PVOID*>(&outResp), &outSize);
        }
        if (NT_SUCCESS(status))
        {
            status = ctx->EnsureMonitor(*inSpec, outResp);
            if (NT_SUCCESS(status))
            {
                bytesWritten = sizeof(KongVddStateResponse);
            }
        }
        break;
    }
    case IOCTL_KONG_VDD_REMOVE_MONITOR:
    {
        KongVddRemoveSpec* inReq = nullptr;
        KongVddStateResponse* outResp = nullptr;
        size_t inSize = 0;
        size_t outSize = 0;
        status = WdfRequestRetrieveInputBuffer(request, sizeof(KongVddRemoveSpec), reinterpret_cast<PVOID*>(&inReq), &inSize);
        if (NT_SUCCESS(status))
        {
            status = WdfRequestRetrieveOutputBuffer(request, sizeof(KongVddStateResponse), reinterpret_cast<PVOID*>(&outResp), &outSize);
        }
        if (NT_SUCCESS(status))
        {
            status = ctx->RemoveMonitor(*inReq, outResp);
            if (NT_SUCCESS(status))
            {
                bytesWritten = sizeof(KongVddStateResponse);
            }
        }
        break;
    }
    default:
        status = STATUS_INVALID_DEVICE_REQUEST;
        break;
    }

    WdfRequestCompleteWithInformation(request, status, bytesWritten);
}

_Use_decl_annotations_
NTSTATUS KongVddAdapterInitFinished(IDDCX_ADAPTER adapterObject, const IDARG_IN_ADAPTER_INIT_FINISHED* pInArgs)
{
    auto* pWrapper = WdfObjectGet_IndirectDeviceContextWrapper(adapterObject);
    if (pWrapper != nullptr && pWrapper->pContext != nullptr)
    {
        pWrapper->pContext->FinishAdapterInit(pInArgs->AdapterInitStatus);
    }
    return STATUS_SUCCESS;
}

_Use_decl_annotations_
NTSTATUS KongVddAdapterCommitModes(IDDCX_ADAPTER adapterObject, const IDARG_IN_COMMITMODES* pInArgs)
{
    UNREFERENCED_PARAMETER(adapterObject);
    UNREFERENCED_PARAMETER(pInArgs);
    return STATUS_SUCCESS;
}

_Use_decl_annotations_
NTSTATUS KongVddParseMonitorDescription(
    const IDARG_IN_PARSEMONITORDESCRIPTION* pInArgs,
    IDARG_OUT_PARSEMONITORDESCRIPTION* pOutArgs)
{
    DisplayModeEntry preferred{};
    const bool hasCustom = ParseCustomModeFromEdid14(
        static_cast<const BYTE*>(pInArgs->MonitorDescription.pData),
        pInArgs->MonitorDescription.DataSize,
        &preferred);

    std::vector<DisplayModeEntry> modes = hasCustom
        ? BuildSupportedModesForSpec(preferred.Width, preferred.Height, preferred.VSync)
        : BuildSupportedModesForSpec(1920, 1080, 60);

    pOutArgs->MonitorModeBufferOutputCount = static_cast<UINT>(modes.size());
    if (pInArgs->MonitorModeBufferInputCount < modes.size())
    {
        return (pInArgs->MonitorModeBufferInputCount > 0) ? STATUS_BUFFER_TOO_SMALL : STATUS_SUCCESS;
    }

    for (UINT i = 0; i < static_cast<UINT>(modes.size()); ++i)
    {
        pInArgs->pMonitorModes[i] = CreateIddCxMonitorMode(
            modes[i].Width,
            modes[i].Height,
            modes[i].VSync,
            IDDCX_MONITOR_MODE_ORIGIN_MONITORDESCRIPTOR);
    }
    pOutArgs->PreferredMonitorModeIdx = 0;
    return STATUS_SUCCESS;
}

_Use_decl_annotations_
NTSTATUS KongVddMonitorGetDefaultModes(
    IDDCX_MONITOR monitorObject,
    const IDARG_IN_GETDEFAULTDESCRIPTIONMODES* pInArgs,
    IDARG_OUT_GETDEFAULTDESCRIPTIONMODES* pOutArgs)
{
    KongVddMonitorSpec spec = {};
    auto* pWrapper = WdfObjectGet_IndirectMonitorContextWrapper(monitorObject);
    if (pWrapper != nullptr && pWrapper->pContext != nullptr)
    {
        spec = pWrapper->pContext->GetTargetSpec();
    }

    const auto modes = BuildSupportedModesForSpec(spec.width, spec.height, spec.refresh_hz);
    pOutArgs->DefaultMonitorModeBufferOutputCount = static_cast<UINT>(modes.size());
    if (pInArgs->DefaultMonitorModeBufferInputCount < modes.size())
    {
        return (pInArgs->DefaultMonitorModeBufferInputCount > 0) ? STATUS_BUFFER_TOO_SMALL : STATUS_SUCCESS;
    }

    for (UINT i = 0; i < static_cast<UINT>(modes.size()); ++i)
    {
        pInArgs->pDefaultMonitorModes[i] = CreateIddCxMonitorMode(
            modes[i].Width,
            modes[i].Height,
            modes[i].VSync,
            IDDCX_MONITOR_MODE_ORIGIN_DRIVER);
    }
    pOutArgs->PreferredMonitorModeIdx = 0;
    return STATUS_SUCCESS;
}

_Use_decl_annotations_
NTSTATUS KongVddMonitorQueryModes(
    IDDCX_MONITOR monitorObject,
    const IDARG_IN_QUERYTARGETMODES* pInArgs,
    IDARG_OUT_QUERYTARGETMODES* pOutArgs)
{
    KongVddMonitorSpec spec = {};
    auto* pWrapper = WdfObjectGet_IndirectMonitorContextWrapper(monitorObject);
    if (pWrapper != nullptr && pWrapper->pContext != nullptr)
    {
        spec = pWrapper->pContext->GetTargetSpec();
    }

    const auto modes = BuildSupportedModesForSpec(spec.width, spec.height, spec.refresh_hz);
    pOutArgs->TargetModeBufferOutputCount = static_cast<UINT>(modes.size());
    if (pInArgs->TargetModeBufferInputCount >= modes.size())
    {
        for (UINT i = 0; i < static_cast<UINT>(modes.size()); ++i)
        {
            pInArgs->pTargetModes[i] = CreateIddCxTargetMode(modes[i].Width, modes[i].Height, modes[i].VSync);
        }
    }
    return STATUS_SUCCESS;
}

_Use_decl_annotations_
NTSTATUS KongVddMonitorAssignSwapChain(IDDCX_MONITOR monitorObject, const IDARG_IN_SETSWAPCHAIN* pInArgs)
{
    auto* pWrapper = WdfObjectGet_IndirectMonitorContextWrapper(monitorObject);
    if (pWrapper != nullptr && pWrapper->pContext != nullptr)
    {
        pWrapper->pContext->AssignSwapChain(
            pInArgs->hSwapChain,
            pInArgs->RenderAdapterLuid,
            pInArgs->hNextSurfaceAvailable);
    }
    return STATUS_SUCCESS;
}

_Use_decl_annotations_
NTSTATUS KongVddMonitorUnassignSwapChain(IDDCX_MONITOR monitorObject)
{
    auto* pWrapper = WdfObjectGet_IndirectMonitorContextWrapper(monitorObject);
    if (pWrapper != nullptr && pWrapper->pContext != nullptr)
    {
        pWrapper->pContext->UnassignSwapChain();
    }
    return STATUS_SUCCESS;
}
