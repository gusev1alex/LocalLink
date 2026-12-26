import SwiftUI
import AppKit

// Re-render only while the menu is open and a displayed value changes.
@MainActor final class SessionPanelState: ObservableObject {
    @Published var devices=[SessionDisplay]()
    @Published var source=""; @Published var hz=""
    @Published var choosing=false; @Published var audio=false; @Published var mic=false
    var act:((String)->Void)?
}
struct SessionBar:View{
    @ObservedObject var state:SessionPanelState
    @LinkState(initialValue:"") private var selection
    @LinkState(initialValue:true) private var expanded
    @AppStorage("llPanelOpacity") private var opacity=0.88
    @AppStorage("llTheme") private var theme=2
    private var visible:[SessionDisplay]{
        let list=state.devices
        if list.count<=2{return list}
        let first=list.first{$0.primary} ?? list[0]
        let rest=list.filter{$0.id != first.id}
        return [first,rest.first{$0.id==selection} ?? rest[0]]
    }
    private var page:Data{
        let displays=visible.map{d -> [String:Any] in
            let title=d.label.components(separatedBy:" · ")
            var parts=[String]()
            if d.primary{parts.append("Основной")}
            if d.id==state.source{parts.append("передаётся")}
            if title.count>1{parts.append(title[1])}
            return ["Name":title[0],"Hint":parts.joined(separator:" · "),"Online":d.primary]
        }
        let idx=visible.firstIndex{$0.id==selection} ?? visible.firstIndex{$0.primary} ?? 0
        let disabled=state.choosing || !visible.indices.contains(idx) || visible[idx].primary || !visible[idx].selectable
        let payload:[String:Any]=["Page":5,"Theme":min(5,max(0,theme)),"Devices":displays,"Hz":state.hz,
           "Selected":expanded ? idx:-1,"Locked":disabled,"Rights":[state.audio ? 1:0,state.mic ? 1:0,0,0]]
        return (try? JSONSerialization.data(withJSONObject:payload,options:.sortedKeys)) ?? Data()
    }
    func click(_ id:String){
        switch id{
        case "tool0":expanded.toggle()
        case "screen0","screen1":
            let i=id=="screen0" ? 0:1
            if visible.indices.contains(i){selection=visible[i].id}
        case "primary":
            if let d=visible.first(where:{$0.id==selection}),d.selectable,!d.primary,!state.choosing{state.act?("primary:"+d.id)}
        default: state.act?(id)
        }
    }
    var body:some View{
        ZStack(alignment:.topLeading){
            Capsule().fill(.thinMaterial).frame(width:486,height:58).offset(x:570,y:35)
            if expanded {RoundedRectangle(cornerRadius:20).fill(.thinMaterial).frame(width:396,height:272).offset(x:660,y:111)}
            CanvasLayer(data:page,invoke:click,transparency:.constant(0)).frame(width:1100,height:687.5).opacity(opacity)
        }
        .frame(width:1100,height:687.5,alignment:.topLeading)
        .offset(x:-550,y:-20)
        .frame(width:530,height:expanded ? 380:90,alignment:.topLeading).clipped()
        .scaleEffect(0.82,anchor:.topLeading)
        .frame(width:435,height:expanded ? 312:74,alignment:.topLeading)
    }
}
