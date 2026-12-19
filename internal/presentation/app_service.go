package presentation

import "tenkyu/internal/features/scan"

type AppService struct {
	scan *scan.Service
}

func NewAppService(scanService *scan.Service) *AppService {
	return &AppService{scan: scanService}
}

func (*AppService) Name() string {
	return "tenkyu"
}
