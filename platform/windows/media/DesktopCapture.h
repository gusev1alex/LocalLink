#pragma once
#include <windows.h>
#include <d3d11.h>
#include <dxgi1_6.h>
#include <utility>

namespace locallink {
template <class T> class Com {
public:
    Com() = default;
    ~Com() { reset(); }
    Com(const Com&) = delete;
    Com& operator=(const Com&) = delete;
    Com(Com&& src) noexcept : ptr_(std::exchange(src.ptr_, nullptr)) {}
    Com& operator=(Com&& src) noexcept {
        if (this != &src) { reset(); ptr_ = std::exchange(src.ptr_, nullptr); }
        return *this;
    }
    void reset() { if (ptr_) ptr_->Release(); ptr_ = nullptr; }
    T** put() { reset(); return &ptr_; }
    T* get() const { return ptr_; }
    T* operator->() const { return ptr_; }
    operator bool() const { return ptr_ != nullptr; }
    template<class U> HRESULT query(Com<U>& out) const {
        return ptr_ ? ptr_->QueryInterface(__uuidof(U), reinterpret_cast<void**>(out.put())) : E_POINTER;
    }
private:
    T* ptr_ = nullptr;
};

struct CapturedFrame {
    Com<ID3D11Texture2D> texture;
    DXGI_OUTDUPL_FRAME_INFO info{};
    D3D11_TEXTURE2D_DESC description{};
};

// Acquire/ReleaseFrame must be called on the same thread. Encoder must finish with
// a texture or copy to its own D3D11 pool before ReleaseFrame. No CPU readback here.
class DesktopCapture {
public:
    ~DesktopCapture() { releaseFrame(); }
    HRESULT open(UINT adapterIndex, UINT outputIndex);
    HRESULT acquire(UINT timeoutMs, CapturedFrame&);
    void releaseFrame();
    ID3D11Device* device() const { return device_.get(); }
    ID3D11DeviceContext* context() const { return context_.get(); }
    DXGI_OUTPUT_DESC output() const { return output_; }
    DXGI_MODE_DESC nominalMode() const { return mode_; }
    const DXGI_ADAPTER_DESC1& adapter() const { return adapterDescription_; }
    bool extendedMonitorInfo() const { return extended_; }
    const DXGI_OUTPUT_DESC1& monitor() const { return monitor_; }
private:
    Com<ID3D11Device> device_;
    Com<ID3D11DeviceContext> context_;
    Com<IDXGIOutputDuplication> source_;
    DXGI_ADAPTER_DESC1 adapterDescription_{};
    DXGI_OUTPUT_DESC output_{};
    DXGI_OUTPUT_DESC1 monitor_{};
    DXGI_MODE_DESC mode_{};
    bool extended_ = false;
    bool held_ = false;
};
}
