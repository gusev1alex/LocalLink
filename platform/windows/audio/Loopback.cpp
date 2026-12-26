#include "../media/DesktopCapture.h"
#include <audioclient.h>
#include <mmdeviceapi.h>
#include <mmreg.h>
#include <initguid.h>
#include <functiondiscoverykeys_devpkey.h>
#include <ksmedia.h>
#include <algorithm>
#include <cmath>
#include <cstdint>
#include <cstdio>
#include <cstring>
#include <cstdlib>
#include <fcntl.h>
#include <io.h>
#include <vector>
#include <string>

using locallink::Com;
namespace {
int fail(const char* stage, HRESULT hr) {
    fprintf(stderr, "WASAPI [%s]: 0x%08lx\n", stage, static_cast<unsigned long>(hr));
    return 3;
}
struct ComThread {
    HRESULT status = CoInitializeEx(nullptr,COINIT_MULTITHREADED);
    ~ComThread(){if (SUCCEEDED(status)) CoUninitialize();}
};
struct Event {
    HANDLE value=CreateEventW(nullptr,FALSE,FALSE,nullptr);
    ~Event(){if(value)CloseHandle(value);}
};
struct Format {
    WAVEFORMATEX* raw=nullptr;
    ~Format(){CoTaskMemFree(raw);}
};
int16_t quantize(float v) noexcept {
    if(!std::isfinite(v))return 0;
    v=std::clamp(v,-1.0f,1.0f);
    return static_cast<int16_t>(std::lrint(v*(v<0?32768.0f:32767.0f)));
}
template<class T> T readValue(const BYTE* p) noexcept {
    T v{};
    std::memcpy(&v,p,sizeof v);
    return v;
}
struct EndpointID {
    LPWSTR text = nullptr;
    ~EndpointID() { CoTaskMemFree(text); }
};
struct PropertyValue {
    PROPVARIANT value{};
    ~PropertyValue() { PropVariantClear(&value); }
};
std::string hexText(const wchar_t* value) {
    if (!value) return {};
    const int size = WideCharToMultiByte(CP_UTF8, WC_ERR_INVALID_CHARS, value, -1, nullptr, 0, nullptr, nullptr);
    if (size < 2 || size > 513) return {};
    std::string utf8(size, '\0');
    if (WideCharToMultiByte(CP_UTF8, WC_ERR_INVALID_CHARS, value, -1, utf8.data(), size, nullptr, nullptr) != size)
        return {};
    static const char hex[] = "0123456789abcdef";
    std::string result;
    for (int i = 0; i < size - 1; ++i) {
        const unsigned char byte = utf8[i];
        result.push_back(hex[byte >> 4]);
        result.push_back(hex[byte & 15]);
    }
    return result;
}
int nibble(char digit) {
    if (digit >= '0' && digit <= '9') return digit - '0';
    if (digit >= 'a' && digit <= 'f') return digit - 'a' + 10;
    return -1;
}
std::wstring unhexText(const char* hex) {
    const size_t size = std::strlen(hex);
    if (size == 0 || size > 1024 || size % 2) return {};
    std::string utf8;
    for (size_t i = 0; i < size; i += 2) {
        const int a = nibble(hex[i]), b = nibble(hex[i+1]);
        if (a < 0 || b < 0 || (a == 0 && b == 0)) return {};
        utf8.push_back(static_cast<char>(a * 16 + b));
    }
    const int count = MultiByteToWideChar(CP_UTF8, MB_ERR_INVALID_CHARS, utf8.data(), static_cast<int>(utf8.size()), nullptr, 0);
    if (count <= 0) return {};
    std::wstring text(count, L'\0');
    if (MultiByteToWideChar(CP_UTF8, MB_ERR_INVALID_CHARS, utf8.data(), static_cast<int>(utf8.size()), text.data(), count) != count)
        return {};
    return text;
}
bool mixSupported(const WAVEFORMATEX* f, bool& floating, bool& pcm) {
    if (!f || f->nChannels < 1 || f->nChannels > 2 || f->nSamplesPerSec < 32000 || f->nSamplesPerSec > 96000)
        return false;
    floating = f->wFormatTag == WAVE_FORMAT_IEEE_FLOAT;
    pcm = f->wFormatTag == WAVE_FORMAT_PCM;
    if (f->wFormatTag == WAVE_FORMAT_EXTENSIBLE && f->cbSize >= 22) {
        const auto ex = reinterpret_cast<const WAVEFORMATEXTENSIBLE*>(f);
        floating = IsEqualGUID(ex->SubFormat, KSDATAFORMAT_SUBTYPE_IEEE_FLOAT);
        pcm = IsEqualGUID(ex->SubFormat, KSDATAFORMAT_SUBTYPE_PCM);
    }
    const unsigned step = f->wBitsPerSample / 8;
    return ((floating && step == 4) || (pcm && (step == 2 || step == 4))) && f->nBlockAlign >= step * f->nChannels;
}
int listEndpoints(IMMDeviceEnumerator* devices, EDataFlow flow) {
    Com<IMMDeviceCollection> endpoints;
    HRESULT hr = devices->EnumAudioEndpoints(flow, DEVICE_STATE_ACTIVE, endpoints.put());
    if (FAILED(hr)) return fail("list-endpoints", hr);
    UINT count = 0;
    if (FAILED(hr = endpoints->GetCount(&count))) return fail("endpoint-count", hr);
    for (UINT i = 0; i < count && i < 128; ++i) {
        Com<IMMDevice> endpoint;
        Com<IPropertyStore> properties;
        EndpointID id;
        PropertyValue name;
        if (FAILED(endpoints->Item(i, endpoint.put())) ||
            FAILED(endpoint->GetId(&id.text)) ||
            FAILED(endpoint->OpenPropertyStore(STGM_READ, properties.put())) ||
            FAILED(properties->GetValue(PKEY_Device_FriendlyName, &name.value)) || name.value.vt != VT_LPWSTR)
            continue;
        if (flow == eRender) {
            Com<IAudioClient> client;
            Format mix;
            bool floating = false, pcm = false;
            if (FAILED(endpoint->Activate(__uuidof(IAudioClient), CLSCTX_INPROC_SERVER, nullptr, reinterpret_cast<void**>(client.put()))) ||
                FAILED(client->GetMixFormat(&mix.raw)) || !mixSupported(mix.raw, floating, pcm))
                continue;
        }
        const auto key = hexText(id.text), label = hexText(name.value.pwszVal);
        if (!key.empty() && !label.empty()) printf("%s\t%s\n", key.c_str(), label.c_str());
    }
    return 0;
}

bool stillDefaultOutput(IMMDeviceEnumerator* devices, const char* selectedID) {
    Com<IMMDevice> current;
    EndpointID id;
    return SUCCEEDED(devices->GetDefaultAudioEndpoint(eRender, eMultimedia, current.put())) &&
        SUCCEEDED(current->GetId(&id.text)) && hexText(id.text) == selectedID;
}

// Each 10 ms input packet is 480 mono S16 samples. Shared mode leaves the
// chosen endpoint available to other applications. No default endpoint is
// used for microphone rendering.
static bool traceAudio() {
    const char* setting = std::getenv("LOCALLINK_WASAPI_TRACE");
    return setting && std::strcmp(setting, "1") == 0;
}

static int64_t qpcNS() {
    LARGE_INTEGER tick{}, frequency{};
    if (!QueryPerformanceCounter(&tick) || !QueryPerformanceFrequency(&frequency) || frequency.QuadPart <= 0) return 0;
    return tick.QuadPart / frequency.QuadPart * 1000000000LL
         + tick.QuadPart % frequency.QuadPart * 1000000000LL / frequency.QuadPart;
}

int renderMicrophone(IAudioClient* client, WORD channels) {
    WAVEFORMATEX input{};
    input.wFormatTag = WAVE_FORMAT_PCM;
    input.nChannels = channels;
    input.nSamplesPerSec = 48000;
    input.wBitsPerSample = 16;
    input.nBlockAlign = channels * 2;
    input.nAvgBytesPerSec = input.nSamplesPerSec * input.nBlockAlign;
    constexpr DWORD flags = AUDCLNT_STREAMFLAGS_AUTOCONVERTPCM | AUDCLNT_STREAMFLAGS_SRC_DEFAULT_QUALITY;
    HRESULT hr = client->Initialize(AUDCLNT_SHAREMODE_SHARED, flags, 400000, 0, &input, nullptr);
    if (FAILED(hr)) return fail("mic-initialize", hr);
    UINT32 capacity = 0;
    if (FAILED(hr = client->GetBufferSize(&capacity))) return fail("mic-capacity", hr);
    Com<IAudioRenderClient> sink;
    if (FAILED(hr = client->GetService(__uuidof(IAudioRenderClient), reinterpret_cast<void**>(sink.put()))))
        return fail("mic-render-service", hr);
    _setmode(_fileno(stdin), _O_BINARY);
    setvbuf(stdin, nullptr, _IONBF, 0);
    int16_t mono[480];
    bool started = false;
    const bool tracing = traceAudio();
    long long played = 0;
    while (const size_t count = fread(mono, sizeof(int16_t), 480, stdin)) {
        UINT32 offset = 0;
        const ULONGLONG deadline = GetTickCount64() + 500;
        while (offset < count) {
            UINT32 padding = 0;
            if (FAILED(hr = client->GetCurrentPadding(&padding))) return fail("mic-padding", hr);
            if (GetTickCount64() > deadline) return fail("mic-device-timeout", E_FAIL);
            // Limit queued voice to two 10 ms periods, while retaining the
            // endpoint's negotiated capacity and its shared-mode fallback.
            const UINT32 target = std::min<UINT32>(capacity, 960);
            if (padding >= target) { Sleep(1); continue; }
            const UINT32 frames = std::min<UINT32>(static_cast<UINT32>(count) - offset, target - padding);
            BYTE* bytes = nullptr;
            if (FAILED(hr = sink->GetBuffer(frames, &bytes))) return fail("mic-get-buffer", hr);
            auto* samples = reinterpret_cast<int16_t*>(bytes);
            for (UINT32 i = 0; i < frames; ++i)
                for (WORD c = 0; c < channels; ++c) samples[i * channels + c] = mono[offset + i];
            if (FAILED(hr = sink->ReleaseBuffer(frames, 0))) return fail("mic-release", hr);
            if (tracing) {
                std::fprintf(stderr, "LLA mic %lld %lld %u %u\n", static_cast<long long>(qpcNS()), played, frames, padding);
                played += frames;
            }
            if (!started) {
                if (FAILED(hr = client->Start())) return fail("mic-start", hr);
                started = true;
            }
            offset += frames;
        }
    }
    if (started) client->Stop();
    return ferror(stdin) ? 3 : 0;
}

}
int main(int argc,char** argv){
    const bool probe = argc >= 2 && std::strcmp(argv[1], "--probe") == 0;
    const bool list = argc == 2 && std::strcmp(argv[1], "--list") == 0;
    const bool recordList = argc == 2 && std::strcmp(argv[1], "--list-recording") == 0;
    const bool current = argc == 2 && std::strcmp(argv[1], "--default") == 0;
    const bool capture = argc >= 2 && std::strcmp(argv[1], "--capture") == 0;
    const bool followDefault = capture && argc == 5 && std::strcmp(argv[4], "--follow-default") == 0;
    const bool selected = (argc == 4 || followDefault) && std::strcmp(argv[2], "--device") == 0;
    const bool render = selected && std::strcmp(argv[1], "--render") == 0;
    if (!render && !list && !recordList && !current && (!(capture || probe) || (argc != 2 && !selected))) {
        fputs("Use --list, --list-recording, --default, --probe, --capture or --render. Endpoints are selected with --device.\n",stderr);
        return 2;
    }
    ComThread com;
    if(FAILED(com.status))return fail("COM",com.status);
    Com<IMMDeviceEnumerator> devices;
    HRESULT hr=CoCreateInstance(__uuidof(MMDeviceEnumerator),nullptr,CLSCTX_INPROC_SERVER,
             __uuidof(IMMDeviceEnumerator),reinterpret_cast<void**>(devices.put()));
    if(FAILED(hr))return fail("enumerator",hr);
    if (list || recordList) return listEndpoints(devices.get(), recordList ? eCapture : eRender);
    Com<IMMDevice> playback;
    if (selected) {
        const auto id = unhexText(argv[3]);
        if (id.empty()) return fail("invalid-render-device-id", E_INVALIDARG);
        if (FAILED(hr = devices->GetDevice(id.c_str(), playback.put()))) return fail("selected-render-device-unavailable", hr);
        DWORD state = 0;
        if (FAILED(hr = playback->GetState(&state))) return fail("selected-render-device-state", hr);
        if (state != DEVICE_STATE_ACTIVE) return fail("selected-render-device-not-active", E_NOTIMPL);
    } else if (FAILED(hr = devices->GetDefaultAudioEndpoint(eRender, eMultimedia, playback.put()))) {
        return fail("no-default-render-device", hr);
    }
    if (current) {
        EndpointID id;
        if (FAILED(hr = playback->GetId(&id.text))) return fail("default-output-id", hr);
        const auto key = hexText(id.text);
        if (key.empty()) return fail("default-output-id", E_INVALIDARG);
        printf("%s\n", key.c_str());
        return 0;
    }
    if (render || selected) {
        Com<IMMEndpoint> endpoint;
        EDataFlow flow{};
        if (FAILED(hr = playback->QueryInterface(__uuidof(IMMEndpoint), reinterpret_cast<void**>(endpoint.put()))) ||
            FAILED(hr = endpoint->GetDataFlow(&flow)) || flow != eRender)
            return fail("selected-render-device-flow", E_INVALIDARG);
    }
    Com<IAudioClient> client;
    if(FAILED(hr=playback->Activate(__uuidof(IAudioClient),CLSCTX_INPROC_SERVER,nullptr,
             reinterpret_cast<void**>(client.put()))))return fail("activate",hr);
    Format format;
    if(FAILED(hr=client->GetMixFormat(&format.raw)))return fail("mix-format",hr);
    const auto f=format.raw;
    bool floating = false, pcm = false;
    if (!mixSupported(f, floating, pcm)) return fail("choose-a-supported-mono-or-stereo-output", E_NOTIMPL);
    if (render) return renderMicrophone(client.get(), f->nChannels);
    const unsigned step = f->wBitsPerSample / 8;
    if(probe){
        printf("audio_output=available sample_rate=%lu channels=%u format=%s%u\n",
            static_cast<unsigned long>(f->nSamplesPerSec),static_cast<unsigned>(f->nChannels),
            floating?"float":"pcm",static_cast<unsigned>(f->wBitsPerSample));
        return 0;
    }
    Event event;
    if(!event.value)return fail("event",HRESULT_FROM_WIN32(GetLastError()));
    if(FAILED(hr=client->Initialize(AUDCLNT_SHAREMODE_SHARED,
        AUDCLNT_STREAMFLAGS_LOOPBACK|AUDCLNT_STREAMFLAGS_EVENTCALLBACK,0,0,f,nullptr)))
        return fail("initialize",hr);
    if(FAILED(hr=client->SetEventHandle(event.value)))return fail("event-handle",hr);
    Com<IAudioCaptureClient> data;
    if(FAILED(hr=client->GetService(__uuidof(IAudioCaptureClient),reinterpret_cast<void**>(data.put()))))
        return fail("capture-service",hr);
    if(FAILED(hr=client->Start()))return fail("start",hr);
    _setmode(_fileno(stdout),_O_BINARY);
    setvbuf(stdout,nullptr,_IONBF,0);
    const bool tracing = traceAudio();
    long long captured = 0;
    printf("LLPCM 1 %lu 2\n",static_cast<unsigned long>(f->nSamplesPerSec));
    std::vector<int16_t> pcmFrame;
    ULONGLONG nextDefaultCheck = GetTickCount64() + 1000;
    for(;;){
        const DWORD wait = WaitForSingleObject(event.value, 500);
        const ULONGLONG now = GetTickCount64();
        if (followDefault && now >= nextDefaultCheck) {
            nextDefaultCheck = now + 1000;
            if (!stillDefaultOutput(devices.get(), argv[3])) {
                client->Stop();
                return fail("default-output-changed", AUDCLNT_E_DEVICE_INVALIDATED);
            }
        }
        if (wait != WAIT_TIMEOUT && wait != WAIT_OBJECT_0)
            return fail("wait", HRESULT_FROM_WIN32(GetLastError()));
        // Read pending packets even if the driver missed a notification.
        // On an idle desktop WASAPI can legitimately report no packets.
        UINT32 available=0;
        if(FAILED(hr=data->GetNextPacketSize(&available)))return fail("packet-size",hr);
        while(available){
            BYTE* bytes=nullptr; UINT32 frames=0; DWORD flags=0;
            if(FAILED(hr=data->GetBuffer(&bytes,&frames,&flags,nullptr,nullptr)))return fail("get-buffer",hr);
            if (tracing) {
                std::fprintf(stderr, "LLA loopback %lld %lld %u %u\n", static_cast<long long>(qpcNS()), captured, frames, static_cast<unsigned>(flags & 7));
                captured += frames;
            }
            if(frames>96000){data->ReleaseBuffer(frames);return fail("oversize-packet",E_FAIL);}
            pcmFrame.resize(static_cast<size_t>(frames)*2);
            if((flags&AUDCLNT_BUFFERFLAGS_SILENT)||!bytes){
                std::fill(pcmFrame.begin(),pcmFrame.end(),0);
            }else{
                for(UINT32 i=0;i<frames;++i)for(unsigned ch=0;ch<2;++ch){
                    const BYTE* p=bytes+i*f->nBlockAlign+(f->nChannels==1?0:ch)*step;
                    const int16_t v=floating?quantize(readValue<float>(p)):
                        step==2?readValue<int16_t>(p):static_cast<int16_t>(readValue<int32_t>(p)>>16);
                    pcmFrame[static_cast<size_t>(i)*2+ch]=v;
                }
            }
            if(FAILED(hr=data->ReleaseBuffer(frames)))return fail("release-buffer",hr);
            if(fwrite(pcmFrame.data(),sizeof(int16_t),pcmFrame.size(),stdout)!=pcmFrame.size()){
                client->Stop();return 0;
            }
            if(FAILED(hr=data->GetNextPacketSize(&available)))return fail("packet-size",hr);
        }
    }
}
