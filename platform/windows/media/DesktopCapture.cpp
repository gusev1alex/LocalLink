#include "DesktopCapture.h"

namespace locallink {
HRESULT DesktopCapture::open(UINT adapterIndex, UINT outputIndex) {
    releaseFrame();
    source_.reset(); context_.reset(); device_.reset();
    extended_ = false;
    Com<IDXGIFactory1> factory;
    HRESULT hr = CreateDXGIFactory1(__uuidof(IDXGIFactory1), reinterpret_cast<void**>(factory.put()));
    if (FAILED(hr)) return hr;
    Com<IDXGIAdapter1> adapter;
    if (FAILED(hr = factory->EnumAdapters1(adapterIndex, adapter.put()))) return hr;
    if (FAILED(hr = adapter->GetDesc1(&adapterDescription_))) return hr;
    if (adapterDescription_.Flags & DXGI_ADAPTER_FLAG_SOFTWARE) return DXGI_ERROR_UNSUPPORTED;
    Com<IDXGIOutput> out;
    if (FAILED(hr = adapter->EnumOutputs(outputIndex, out.put()))) return hr;
    if (FAILED(hr = out->GetDesc(&output_))) return hr;
    if (!output_.AttachedToDesktop) return DXGI_ERROR_NOT_FOUND;
    Com<IDXGIOutput6> monitor;
    if (SUCCEEDED(out.query(monitor)) && SUCCEEDED(monitor->GetDesc1(&monitor_))) extended_ = true;
    if (FAILED(hr = D3D11CreateDevice(adapter.get(), D3D_DRIVER_TYPE_UNKNOWN, nullptr,
          D3D11_CREATE_DEVICE_BGRA_SUPPORT, nullptr, 0, D3D11_SDK_VERSION,
          device_.put(), nullptr, context_.put()))) return hr;
    Com<IDXGIOutput5> modern;
    if (SUCCEEDED(out.query(modern))) {
        const DXGI_FORMAT formats[] = {
            DXGI_FORMAT_R10G10B10A2_UNORM, DXGI_FORMAT_R16G16B16A16_FLOAT,
            DXGI_FORMAT_B8G8R8A8_UNORM, DXGI_FORMAT_R8G8B8A8_UNORM
        };
        hr = modern->DuplicateOutput1(device_.get(), 0, ARRAYSIZE(formats), formats, source_.put());
        if (FAILED(hr) && hr != E_INVALIDARG && hr != DXGI_ERROR_UNSUPPORTED) return hr;
    }
    if (!source_) {
        Com<IDXGIOutput1> basic;
        if (FAILED(hr = out.query(basic))) return hr;
        if (FAILED(hr = basic->DuplicateOutput(device_.get(), source_.put()))) return hr;
    }
    DXGI_OUTDUPL_DESC description{};
    source_->GetDesc(&description);
    mode_ = description.ModeDesc;
    return S_OK;
}
HRESULT DesktopCapture::acquire(UINT timeoutMs, CapturedFrame& f) {
    if (!source_ || held_) return DXGI_ERROR_INVALID_CALL;
    f.texture.reset();
    Com<IDXGIResource> resource;
    const HRESULT hr = source_->AcquireNextFrame(timeoutMs, &f.info, resource.put());
    if (FAILED(hr)) return hr;
    held_ = true;
    if (FAILED(resource.query(f.texture))) { releaseFrame(); return E_NOINTERFACE; }
    f.texture->GetDesc(&f.description);
    return S_OK;
}
void DesktopCapture::releaseFrame() {
    if (held_ && source_) source_->ReleaseFrame();
    held_ = false;
}
}
