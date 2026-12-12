#pragma once

#define NOMINMAX
#include <windows.h>
#include <bugcodes.h>
#include <wudfwdm.h>
#include <wdf.h>
#include <iddcx.h>

#include <dxgi1_5.h>
#include <d3d11_2.h>
#include <avrt.h>
#include <wrl.h>

#include <array>
#include <memory>
#include <vector>

#include "IoctlProtocol.h"

namespace Microsoft
{
    namespace WRL
    {
        namespace Wrappers
        {
            typedef HandleT<HandleTraits::HANDLENullTraits> Thread;
        }
    }
}

namespace Kong
{
    namespace VirtualDisplay
    {
        struct DisplayModeEntry
        {
            DWORD Width;
            DWORD Height;
            DWORD VSync;
        };

        struct Direct3DDevice
        {
            explicit Direct3DDevice(LUID adapterLuid);
            Direct3DDevice();
            HRESULT Init();

            LUID AdapterLuid;
            Microsoft::WRL::ComPtr<IDXGIFactory5> DxgiFactory;
            Microsoft::WRL::ComPtr<IDXGIAdapter1> Adapter;
            Microsoft::WRL::ComPtr<ID3D11Device> Device;
            Microsoft::WRL::ComPtr<ID3D11DeviceContext> DeviceContext;
        };

        class SwapChainProcessor
        {
        public:
            SwapChainProcessor(IDDCX_SWAPCHAIN hSwapChain, std::shared_ptr<Direct3DDevice> device, HANDLE newFrameEvent);
            ~SwapChainProcessor();

            // Valid only when the termination event and worker thread were both created.
            bool IsValid() const { return m_hTerminateEvent.IsValid() && m_hThread.IsValid(); }

        private:
            static DWORD CALLBACK RunThread(LPVOID argument);
            void Run();
            void RunCore();

            IDDCX_SWAPCHAIN m_hSwapChain;
            std::shared_ptr<Direct3DDevice> m_Device;
            HANDLE m_hAvailableBufferEvent;
            Microsoft::WRL::Wrappers::Thread m_hThread;
            Microsoft::WRL::Wrappers::Event m_hTerminateEvent;
        };

        struct VirtualMonitorSlot
        {
            bool Active = false;
            IDDCX_MONITOR Monitor = nullptr;
            KongVddMonitorSpec Spec = {};
            std::array<BYTE, 128> Edid = {};
            GUID ContainerId = {};
        };

        class IndirectMonitorContext
        {
        public:
            explicit IndirectMonitorContext(_In_ IDDCX_MONITOR monitor);
            virtual ~IndirectMonitorContext();

            void AssignSwapChain(IDDCX_SWAPCHAIN swapChain, LUID renderAdapter, HANDLE newFrameEvent);
            void UnassignSwapChain();
            void SetTargetSpec(const KongVddMonitorSpec& spec);
            KongVddMonitorSpec GetTargetSpec() const;

        private:
            IDDCX_MONITOR m_Monitor;
            mutable CRITICAL_SECTION m_Lock;
            KongVddMonitorSpec m_TargetSpec = {};
            std::unique_ptr<SwapChainProcessor> m_ProcessingThread;
        };

        class IndirectDeviceContext
        {
        public:
            explicit IndirectDeviceContext(_In_ WDFDEVICE wdfDevice);
            virtual ~IndirectDeviceContext();

            void InitAdapter();
            void FinishAdapterInit(NTSTATUS initStatus);

            NTSTATUS EnsureMonitor(const KongVddMonitorSpec& spec, _Out_ KongVddStateResponse* outState);
            NTSTATUS RemoveMonitor(const KongVddRemoveSpec& req, _Out_ KongVddStateResponse* outState);
            NTSTATUS QueryState(uint32_t connectorIndex, _Out_ KongVddStateResponse* outState);

        private:
            NTSTATUS CreateAndArriveMonitor(UINT connectorIndex, const KongVddMonitorSpec& spec);
            NTSTATUS DepartMonitorSlot(VirtualMonitorSlot& slot);
            void FillStateLocked(uint32_t connectorIndex, _Out_ KongVddStateResponse* outState) const;
            UINT CountActiveLocked() const;

            WDFDEVICE m_WdfDevice;
            IDDCX_ADAPTER m_Adapter = nullptr;
            bool m_AdapterReady = false;
            CRITICAL_SECTION m_Lock;
            std::array<VirtualMonitorSlot, KONG_VDD_MAX_MONITORS> m_Slots;
        };

        void BuildEdid14Block(
            uint32_t width,
            uint32_t height,
            uint32_t refreshHz,
            uint32_t hidpi,
            uint32_t connectorIndex,
            _Out_writes_(128) BYTE* outEdid);

        bool ParseCustomModeFromEdid14(
            _In_reads_(dataSize) const BYTE* data,
            size_t dataSize,
            _Out_ DisplayModeEntry* outMode);

        std::vector<DisplayModeEntry> BuildSupportedModesForSpec(uint32_t width, uint32_t height, uint32_t refreshHz);
    }
}
